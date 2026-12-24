package web

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/files"
)

func (h *harness) put(p, body string) {
	h.t.Helper()
	r := h.do("PUT", "/api/files/content?overwrite=1&path="+url.QueryEscape(p), body, nil)
	r.Body.Close()
	if r.StatusCode != 201 {
		h.t.Fatalf("put %s: %d", p, r.StatusCode)
	}
}

func (h *harness) body(r *http.Response) string {
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	return string(b)
}

func TestRestoreOldestVersion(t *testing.T) {
	for _, mode := range []string{files.ModeSimple, files.ModeTrashcan} {
		h := newHarness(t)
		h.s.Versions.SetRetention(1, files.Retention{Mode: mode, Keep: 2})
		for _, c := range []string{"one", "two", "three"} {
			h.put("/d.txt", c)
		}
		v := h.versions("/d.txt")
		want := h.body(h.do("GET", "/api/versions/"+v[len(v)-1].ID+"/content", "", nil))
		if r := h.do("POST", "/api/versions/"+v[len(v)-1].ID+"/restore", "", nil); r.StatusCode != 200 {
			t.Fatalf("%s: %d", mode, r.StatusCode)
		}
		if got := h.read("/d.txt"); got != want {
			t.Fatalf("%s: %q, want %q", mode, got, want)
		}
		if n := h.versions("/d.txt"); len(n) != len(v) || h.body(h.do("GET", "/api/versions/"+n[0].ID+"/content", "", nil)) != "three" {
			t.Fatalf("%s: versions after %+v", mode, n)
		}
	}
}

func TestDavFailedMoveKeepsDestination(t *testing.T) {
	h := newHarness(t)
	h.put("/keep.txt", "precious")
	h.do("POST", "/api/files/mkdir", `{"path":"/dir"}`, nil).Body.Close()
	h.put("/dir/in.txt", "inside")
	dst := func(p string) map[string]string { return map[string]string{"Destination": h.srv.URL + "/dav" + p} }
	for _, m := range []string{"MOVE", "COPY"} {
		if r := h.dav(m, "/dav/missing.txt", nil, dst("/keep.txt")); r.StatusCode != 404 || h.read("/keep.txt") != "precious" {
			t.Fatalf("%s: %d %q", m, r.StatusCode, h.read("/keep.txt"))
		}
		if r := h.dav(m, "/dav/dir/in.txt", nil, dst("/dir")); r.StatusCode != 403 || h.read("/dir/in.txt") != "inside" {
			t.Fatalf("%s onto its folder: %d", m, r.StatusCode)
		}
	}
	h.put("/new.txt", "newer")
	if r := h.dav("COPY", "/dav/new.txt", nil, dst("/keep.txt")); r.StatusCode != 204 || h.read("/keep.txt") != "newer" || len(h.versions("/keep.txt")) != 1 {
		t.Fatalf("copy over: %d", r.StatusCode)
	}
}

func TestDavCutOffUpload(t *testing.T) {
	h := newHarness(t)
	h.put("/a.txt", "whole")
	for _, p := range []string{"/a.txt", "/b.txt"} {
		c, _ := net.Dial("tcp", strings.TrimPrefix(h.srv.URL, "http://"))
		fmt.Fprintf(c, "PUT /dav%s HTTP/1.1\r\nHost: x\r\nAuthorization: Basic YWxpY2U6YWxpY2UtcGFzc3dvcmQ=\r\nContent-Length: 1000\r\n\r\nhalf", p)
		time.Sleep(150 * time.Millisecond)
		c.Close()
	}
	time.Sleep(200 * time.Millisecond)
	if h.read("/a.txt") != "whole" || h.exists("/b.txt") {
		t.Fatalf("%q, b there: %v", h.read("/a.txt"), h.exists("/b.txt"))
	}
	if l, _ := os.ReadDir(filepath.Join(h.data, "tmp")); len(l) != 0 {
		t.Fatalf("%d temp files left", len(l))
	}
	// no size told: the quota still counts
	h.s.Store.UpdateUser(1, true, 1000)
	send := func(p string, n int) int {
		req, _ := http.NewRequest("PUT", h.srv.URL+"/dav"+p, io.MultiReader(strings.NewReader(strings.Repeat("x", n))))
		req.SetBasicAuth("alice", "alice-password")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if c := send("/big", 5000); c != 507 || h.exists("/big") {
		t.Fatal("over the quota:", c)
	}
	if c := send("/small", 100); c != 201 || !h.exists("/small") {
		t.Fatal("within the quota:", c)
	}
}

func TestCommandsLeaveTmpAlone(t *testing.T) {
	h := newHarness(t)
	p := filepath.Join(h.data, "tmp", "busy")
	os.WriteFile(p, nil, 0o600)
	s, _ := files.New(h.data)
	if _, err := os.Stat(p); err != nil {
		t.Fatal("a second process took it away")
	}
	if s.CleanTmp(); !os.IsNotExist(func() error { _, err := os.Stat(p); return err }()) {
		t.Fatal("not cleaned")
	}
}

func TestShareUploadsOfOneName(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/api/files/mkdir", `{"path":"/In"}`, nil).Body.Close()
	var sh struct{ Token string }
	decode(t, h.do("POST", "/api/shares", `{"path":"/In","kind":"request"}`, nil), &sh)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.anon(nil, "PUT", "/api/s/"+sh.Token+"/upload?name=a.txt", fmt.Sprintf("content %02d", i)).Body.Close()
		}()
	}
	wg.Wait()
	l, _ := os.ReadDir(filepath.Join(h.data, "files", "1", "In"))
	seen := map[string]bool{}
	for _, e := range l {
		seen[h.read("/In/"+e.Name())] = true
	}
	if len(seen) != 12 {
		t.Fatalf("%d of 12 kept", len(seen))
	}
}

func TestDownloadLimitWithRanges(t *testing.T) {
	h := newHarness(t)
	h.put("/f.bin", "0123456789")
	var sh struct{ Token string }
	decode(t, h.do("POST", "/api/shares", `{"path":"/f.bin","kind":"link","maxDownloads":1}`, nil), &sh)
	get := func(rg string) int {
		req, _ := http.NewRequest("GET", h.srv.URL+"/api/s/"+sh.Token+"/file?path=/f.bin", nil)
		if rg != "" {
			req.Header.Set("Range", rg)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if a, b := get("bytes=1-4"), get("bytes=5-"); a != 206 || b != 206 {
		t.Fatal("one download in parts:", a, b)
	}
	if c := get(""); c != 410 {
		t.Fatal("limit passed:", c)
	}
}

func TestUserIDsAreNotReused(t *testing.T) {
	h := newHarness(t)
	a, _ := h.s.Store.CreateUser("bob", "bob-password1", false, 0)
	h.s.Store.DeleteUser(a.ID)
	b, err := h.s.Store.CreateUser("eve", "eve-password1", false, 0)
	if err != nil || b.ID <= a.ID {
		t.Fatal(a, b, err)
	}
	h.s.Store.ReserveIDs(50)
	if c, _ := h.s.Store.CreateUser("kim", "kim-password1", false, 0); c.ID != 51 {
		t.Fatal(c)
	}
}

func TestDeleteGoesOn(t *testing.T) {
	h := newHarness(t)
	h.put("/a", "a")
	h.put("/c", "c")
	var d struct {
		Trashed []files.TrashItem
		Failed  []string
	}
	decode(t, h.do("POST", "/api/files/delete", `{"paths":["/a","/gone","/c"]}`, nil), &d)
	if len(d.Trashed) != 2 || len(d.Failed) != 1 || h.exists("/c") {
		t.Fatalf("%+v", d)
	}
	r := h.do("POST", "/api/trash/restore", fmt.Sprintf(`{"ids":["%s","nope","%s"]}`, d.Trashed[0].ID, d.Trashed[1].ID), nil)
	if h.body(r); r.StatusCode != 200 || !h.exists("/a") || !h.exists("/c") {
		t.Fatal(r.StatusCode)
	}
	if r := h.do("POST", "/api/files/delete", `{"paths":["/gone"]}`, nil); r.StatusCode != 404 {
		t.Fatal(r.StatusCode)
	}
}

func TestStarAndAlbumFollowTheTrash(t *testing.T) {
	h := newHarness(t)
	h.put("/p.jpg", "x")
	h.put("/q.jpg", "y")
	h.do("POST", "/api/star", `{"path":"/p.jpg","starred":true}`, nil).Body.Close()
	h.do("POST", "/api/albums", `{"name":"A","paths":["/p.jpg","/q.jpg"]}`, nil).Body.Close()
	h.do("POST", "/api/albums/1", `{"cover":"/p.jpg"}`, nil).Body.Close()
	h.do("POST", "/api/albums/1", `{"name":"B"}`, nil).Body.Close()
	type album struct {
		Name, Cover string
		Count       int
	}
	albums := func() album {
		var d struct{ Albums []album }
		decode(t, h.do("GET", "/api/albums", "", nil), &d)
		return d.Albums[0]
	}
	starred := func() bool {
		var d struct{ Items []found }
		decode(t, h.do("GET", "/api/media", "", nil), &d)
		for _, f := range d.Items {
			if f.Path == "/p.jpg" {
				return f.Starred
			}
		}
		return false
	}
	if a := albums(); a != (album{"B", "/p.jpg", 2}) || !starred() {
		t.Fatalf("%+v %v", a, starred())
	}
	h.do("POST", "/api/files/move", `{"from":"/p.jpg","to":"/r.jpg"}`, nil).Body.Close()
	if a := albums(); a.Cover != "/r.jpg" {
		t.Fatalf("%+v", a)
	}
	h.do("POST", "/api/files/move", `{"from":"/r.jpg","to":"/p.jpg"}`, nil).Body.Close()
	var d struct{ Trashed []files.TrashItem }
	decode(t, h.do("POST", "/api/files/delete", `{"paths":["/p.jpg"]}`, nil), &d)
	if a := albums(); a.Count != 1 || a.Cover != "/q.jpg" {
		t.Fatalf("in the trash: %+v", a)
	}
	h.put("/p.jpg", "another")
	if starred() {
		t.Fatal("a new file got the star of the deleted one")
	}
	os.Remove(filepath.Join(h.data, "files", "1", "p.jpg"))
	h.do("POST", "/api/trash/restore", `{"ids":["`+d.Trashed[0].ID+`"]}`, nil).Body.Close()
	if a := albums(); a.Count != 2 || a.Cover != "/p.jpg" || !starred() {
		t.Fatalf("restored: %+v %v", a, starred())
	}
}

func TestCheckFollowsAutoSort(t *testing.T) {
	h := newHarness(t)
	h.put("/Docs/a.pdf", "pdf")
	h.s.Activity.Add(activity.Entry{UserID: 1, Action: "move", Path: "/In/a.pdf", To: "/Docs/a.pdf", Device: activity.AutoSort})
	h.s.Activity.Flush()
	r := h.body(h.do("POST", "/api/files/hashes", `{"paths":["/In/a.pdf","/In/b.pdf"]}`, nil))
	if !strings.Contains(r, `"at":"/Docs/a.pdf"`) || strings.Count(r, "missing") != 1 {
		t.Fatal(r)
	}
}

func TestSameDateOtherContent(t *testing.T) {
	h := newHarness(t)
	put := func(c string) string {
		h.do("PUT", "/api/files/content?overwrite=1&mtime=1700000000000&path=/a.txt", c, nil).Body.Close()
		r := h.do("GET", "/api/files/content?path=/a.txt", "", nil)
		h.body(r)
		return r.Header.Get("ETag")
	}
	tag := put("one")
	if r := h.do("GET", "/api/files/content?path=/a.txt", "", map[string]string{"If-None-Match": tag}); r.StatusCode != 304 {
		t.Fatal(r.StatusCode)
	}
	put("three")
	if r := h.do("GET", "/api/files/content?path=/a.txt", "", map[string]string{"If-None-Match": tag}); r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
}

func TestThumbsCleaned(t *testing.T) {
	h := newHarness(t)
	h.put("/p.jpg", "not a picture")
	root := filepath.Join(h.data, "files", "1")
	dir := filepath.Join(h.data, "thumbs", "1", "ab")
	os.MkdirAll(dir, 0o755)
	stale := filepath.Join(dir, "abcd.jpg")
	os.WriteFile(stale, nil, 0o644)
	long := time.Now().Add(-48 * time.Hour)
	os.Chtimes(stale, long, long)
	if n := h.s.Thumbs.Clean(context.Background(), map[int64]string{1: root}); n != 1 {
		t.Fatal(n)
	}
}
