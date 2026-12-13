package web

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/reapertakumi/aerovault/internal/guard"
)

// anon makes requests without alice's session.
func (h *harness) anon(jar http.CookieJar, method, path, body string) *http.Response {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	req.Header.Set("X-AV", "1")
	r, err := (&http.Client{Jar: jar}).Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func TestShareLinks(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/files/content?path=/Trip/a.txt", "hello", nil).Body.Close()
	h.do("PUT", "/api/files/content?path=/Trip/sub/b.txt", "bee", nil).Body.Close()
	h.do("PUT", "/api/files/content?path=/secret.txt", "no", nil).Body.Close()

	var sh struct {
		ID    int64
		Token string
	}
	decode(t, h.do("POST", "/api/shares", `{"path":"/Trip","kind":"link","password":"pw1","maxDownloads":2}`, nil), &sh)
	jar, _ := cookiejar.New(nil)
	if r := h.anon(jar, "GET", "/api/s/"+sh.Token+"/list?path=/", ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("locked list: %d", r.StatusCode)
	}
	if r := h.anon(jar, "POST", "/api/s/"+sh.Token+"/unlock", `{"password":"nope"}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong password: %d", r.StatusCode)
	}
	if r := h.anon(jar, "POST", "/api/s/"+sh.Token+"/unlock", `{"password":"pw1"}`); r.StatusCode != 200 {
		t.Fatalf("unlock: %d", r.StatusCode)
	}
	var list struct {
		Path    string
		Entries []struct{ Name string }
	}
	decode(t, h.anon(jar, "GET", "/api/s/"+sh.Token+"/list?path=/sub", ""), &list)
	if list.Path != "/sub" || len(list.Entries) != 1 || list.Entries[0].Name != "b.txt" {
		t.Fatalf("list: %+v", list)
	}
	// no way out of the shared folder
	for _, p := range []string{"/../secret.txt", "/..%2Fsecret.txt", "/sub/../../secret.txt"} {
		if r := h.anon(jar, "GET", "/api/s/"+sh.Token+"/file?path="+p, ""); r.StatusCode == 200 {
			t.Fatalf("escaped with %s", p)
		}
	}
	r := h.anon(jar, "GET", "/api/s/"+sh.Token+"/file?path=/a.txt&download=1", "")
	b, _ := io.ReadAll(r.Body)
	if string(b) != "hello" {
		t.Fatalf("file: %d %q", r.StatusCode, b)
	}
	h.anon(jar, "GET", "/api/s/"+sh.Token+"/file?path=/a.txt", "").Body.Close()
	if r := h.anon(jar, "GET", "/api/s/"+sh.Token+"/file?path=/a.txt", ""); r.StatusCode != http.StatusGone {
		t.Fatalf("download limit: %d", r.StatusCode)
	}
	// read-only links take no uploads
	if r := h.anon(jar, "PUT", "/api/s/"+sh.Token+"/upload?name=x.txt", "x"); r.StatusCode != http.StatusGone && r.StatusCode != http.StatusForbidden {
		t.Fatalf("upload to link: %d", r.StatusCode)
	}

	// a share follows its folder when it is renamed
	h.do("POST", "/api/files/move", `{"from":"/Trip","to":"/Holiday"}`, nil).Body.Close()
	var all struct {
		Owned []struct{ Path string }
	}
	decode(t, h.do("GET", "/api/shares", "", nil), &all)
	if len(all.Owned) != 1 || all.Owned[0].Path != "/Holiday" {
		t.Fatalf("after move: %+v", all.Owned)
	}

	// file request: upload only, never overwrite, no listing
	var req struct{ Token string }
	decode(t, h.do("POST", "/api/shares", `{"path":"/Holiday","kind":"request"}`, nil), &req)
	jar2, _ := cookiejar.New(nil)
	if r := h.anon(jar2, "GET", "/api/s/"+req.Token+"/list", ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("request list: %d", r.StatusCode)
	}
	var up struct{ Name string }
	decode(t, h.anon(jar2, "PUT", "/api/s/"+req.Token+"/upload?name=a.txt&path=/sub", "new"), &up)
	if up.Name != "a (2).txt" {
		t.Fatalf("upload name %q", up.Name)
	}
	r = h.do("GET", "/api/files/content?path=/Holiday/a.txt", "", nil)
	if b, _ := io.ReadAll(r.Body); string(b) != "hello" {
		t.Fatalf("overwrote: %q", b)
	}
	if r := h.anon(jar2, "PUT", "/api/s/"+req.Token+"/upload?name=..%2Fevil.txt", "x"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad name: %d", r.StatusCode)
	}

	// turning a link off
	if r := h.do("DELETE", "/api/shares/"+itoa(sh.ID), "", nil); r.StatusCode != 200 {
		t.Fatalf("delete: %d", r.StatusCode)
	}
	if r := h.anon(jar, "GET", "/api/s/"+sh.Token, ""); r.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted link: %d", r.StatusCode)
	}
}

func TestShareWithUser(t *testing.T) {
	h := newHarness(t)
	if _, err := h.s.Store.CreateUser("bob", "bob-password", false, 0); err != nil {
		t.Fatal(err)
	}
	h.do("PUT", "/api/files/content?path=/Team/plan.md", "plan", nil).Body.Close()
	var sh struct{ Token string }
	decode(t, h.do("POST", "/api/shares", `{"path":"/Team","kind":"user","toUser":"bob","canWrite":true}`, nil), &sh)

	anon, _ := cookiejar.New(nil)
	if r := h.anon(anon, "GET", "/api/s/"+sh.Token, ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", r.StatusCode)
	}
	bob, _ := cookiejar.New(nil)
	if r := h.anon(bob, "POST", "/api/login", `{"username":"bob","password":"bob-password"}`); r.StatusCode != 200 {
		t.Fatalf("bob login: %d", r.StatusCode)
	}
	var with struct {
		WithMe []struct{ Token, Owner string }
	}
	decode(t, h.anon(bob, "GET", "/api/shares", ""), &with)
	if len(with.WithMe) != 1 || with.WithMe[0].Owner != "alice" {
		t.Fatalf("withMe: %+v", with)
	}
	if r := h.anon(bob, "PUT", "/api/s/"+sh.Token+"/upload?name=notes.md&path=/", "hi"); r.StatusCode != http.StatusCreated {
		t.Fatalf("bob upload: %d", r.StatusCode)
	}
	if r := h.anon(bob, "POST", "/api/s/"+sh.Token+"/delete", `{"paths":["/plan.md"]}`); r.StatusCode != 200 {
		t.Fatalf("bob delete: %d", r.StatusCode)
	}
	var trash struct{ Items []struct{ Path string } }
	decode(t, h.do("GET", "/api/trash", "", nil), &trash)
	if len(trash.Items) != 1 {
		t.Fatalf("alice's trash: %+v", trash)
	}
	if r := h.anon(bob, "POST", "/api/s/"+sh.Token+"/delete", `{"paths":["/"]}`); r.StatusCode == 200 {
		t.Fatal("deleted the shared folder itself")
	}
}

func TestRansomwareGuard(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < guard.Threshold; i++ {
		h.dav("PUT", "/dav/f"+itoa(int64(i))+".txt", []byte("x"), nil)
	}
	for i := 0; i < guard.Threshold; i++ {
		if r := h.dav("PUT", "/dav/f"+itoa(int64(i))+".txt", []byte("locked"), nil); r.StatusCode == http.StatusLocked {
			if i < guard.Threshold-1 {
				t.Fatalf("stopped too early at %d", i)
			}
		}
	}
	if r := h.dav("DELETE", "/dav/f1.txt", nil, nil); r.StatusCode != http.StatusLocked {
		t.Fatalf("not stopped: %d", r.StatusCode)
	}
	if r := h.dav("GET", "/dav/f1.txt", nil, nil); r.StatusCode != 200 {
		t.Fatalf("reads should still work: %d", r.StatusCode)
	}
	var g struct{ Blocks []any }
	decode(t, h.do("GET", "/api/me/guard", "", nil), &g)
	if len(g.Blocks) != 1 {
		t.Fatalf("blocks: %+v", g)
	}
	h.do("POST", "/api/me/guard/release", "", nil).Body.Close()
	if r := h.dav("DELETE", "/dav/f1.txt", nil, nil); r.StatusCode >= 300 {
		t.Fatalf("after release: %d", r.StatusCode)
	}
}
