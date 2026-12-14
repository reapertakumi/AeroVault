package web

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTags(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/files/content?path=/Docs/tax.pdf", "pdf", nil).Body.Close()
	h.do("PUT", "/api/files/content?path=/Docs/old/a.txt", "a", nil).Body.Close()
	var tag struct{ ID int64 }
	decode(t, h.do("POST", "/api/tags", `{"name":" Taxes ","color":"#e5484d"}`, nil), &tag)
	if r := h.do("POST", "/api/tags", `{"name":"taxes"}`, nil); r.StatusCode != http.StatusConflict {
		t.Fatalf("same name: %d", r.StatusCode)
	}
	if r := h.do("POST", "/api/tags", `{"name":"x","color":"red"}`, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad colour: %d", r.StatusCode)
	}
	id := fmt.Sprint(tag.ID)
	if r := h.do("POST", "/api/tags/"+id+"/items", `{"paths":["/Docs/tax.pdf","/Docs/old"],"on":true}`, nil); r.StatusCode != 200 {
		t.Fatalf("tag items: %d", r.StatusCode)
	}
	var list struct {
		Entries []struct {
			Name string
			Tags []int64
		}
	}
	decode(t, h.do("GET", "/api/files?path=/Docs", "", nil), &list)
	n := 0
	for _, e := range list.Entries {
		if len(e.Tags) == 1 && e.Tags[0] == tag.ID {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("listing tags: %+v", list.Entries)
	}

	// a tagged folder is renamed: its tag follows
	h.do("POST", "/api/files/move", `{"from":"/Docs/old","to":"/Docs/archive"}`, nil).Body.Close()
	var items struct{ Items []struct{ Path string } }
	decode(t, h.do("GET", "/api/tags/"+id+"/items", "", nil), &items)
	if len(items.Items) != 2 || items.Items[0].Path != "/Docs/archive" {
		t.Fatalf("after move: %+v", items.Items)
	}
	// to the trash and back: the tag comes back too
	var del struct{ Trashed []struct{ ID string } }
	decode(t, h.do("POST", "/api/files/delete", `{"paths":["/Docs/tax.pdf"]}`, nil), &del)
	decode(t, h.do("GET", "/api/tags/"+id+"/items", "", nil), &items)
	if len(items.Items) != 1 {
		t.Fatalf("trashed item still listed: %+v", items.Items)
	}
	h.do("POST", "/api/trash/restore", `{"ids":["`+del.Trashed[0].ID+`"]}`, nil).Body.Close()
	decode(t, h.do("GET", "/api/tags/"+id+"/items", "", nil), &items)
	if len(items.Items) != 2 {
		t.Fatalf("restored item lost its tag: %+v", items.Items)
	}
	// another user can't use alice's tag
	if _, err := h.s.Store.CreateUser("bob", "bob-password", false, 0); err != nil {
		t.Fatal(err)
	}
	h.do("POST", "/api/logout", "", nil).Body.Close()
	h.do("POST", "/api/login", `{"username":"bob","password":"bob-password"}`, nil).Body.Close()
	if r := h.do("GET", "/api/tags/"+id+"/items", "", nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("bob reads alice's tag: %d", r.StatusCode)
	}
	if r := h.do("DELETE", "/api/tags/"+id, "", nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("bob deletes alice's tag: %d", r.StatusCode)
	}
}

func TestAutoSort(t *testing.T) {
	h := newHarness(t)
	h.s.Sorter.delay = 50 * time.Millisecond
	var rule struct{ ID int64 }
	if r := h.do("POST", "/api/autosort/rules", `{"folder":"/Downloads","exts":["pdf"],"dest":"/Downloads","enabled":true}`, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("rule that moves nowhere: %d", r.StatusCode)
	}
	if r := h.do("POST", "/api/autosort/rules", `{"folder":"/Downloads","dest":"/PDFs","enabled":true}`, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("rule without files: %d", r.StatusCode)
	}
	decode(t, h.do("POST", "/api/autosort/rules", `{"folder":"/Downloads","exts":[".PDF, epub"],"dest":"/Docs/{year}","enabled":true}`, nil), &rule)

	// off at first: a new file stays
	h.do("PUT", "/api/files/content?path=/Downloads/a.pdf", "a", nil).Body.Close()
	time.Sleep(200 * time.Millisecond)
	root := filepath.Join(h.data, "files", "1")
	if _, err := os.Stat(filepath.Join(root, "Downloads", "a.pdf")); err != nil {
		t.Fatal("moved while auto-sort is off")
	}
	h.do("PUT", "/api/autosort", `{"enabled":true}`, nil).Body.Close()
	year := fmt.Sprint(time.Now().Year())
	os.MkdirAll(filepath.Join(root, "Docs", year), 0o750)
	os.WriteFile(filepath.Join(root, "Docs", year, "b.pdf"), []byte("old"), 0o640)
	h.do("PUT", "/api/files/content?path=/Downloads/b.pdf", "new", nil).Body.Close()
	h.do("PUT", "/api/files/content?path=/Downloads/c.txt", "c", nil).Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(root, "Docs", year, "b (2).pdf")); err == nil && string(b) == "new" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("b.pdf was not sorted next to the existing one")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(root, "Downloads", "c.txt")); err != nil {
		t.Fatal("a file the rule doesn't match was moved")
	}
	// Run now sorts what was already there
	var run struct{ Moved int }
	decode(t, h.do("POST", fmt.Sprintf("/api/autosort/rules/%d/run", rule.ID), "", nil), &run)
	if run.Moved != 1 {
		t.Fatalf("run now moved %d", run.Moved)
	}
	// the watched folder is renamed: the rule follows it
	h.do("POST", "/api/files/move", `{"from":"/Downloads","to":"/Inbox"}`, nil).Body.Close()
	var got struct {
		Enabled bool
		Rules   []struct {
			Folder string
			Moved  int
		}
	}
	decode(t, h.do("GET", "/api/autosort", "", nil), &got)
	if !got.Enabled || len(got.Rules) != 1 || got.Rules[0].Folder != "/Inbox" || got.Rules[0].Moved != 2 {
		t.Fatalf("rules: %+v", got)
	}
}

func TestBranding(t *testing.T) {
	h := newHarness(t)
	if r := h.do("PUT", "/api/admin/branding", `{"name":"  Family   Cloud "}`, nil); r.StatusCode != 200 {
		t.Fatalf("name: %d", r.StatusCode)
	}
	if r := h.do("PUT", "/api/admin/branding/logo", "<svg onload=alert(1)>", nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("svg logo: %d", r.StatusCode)
	}
	if r := h.do("PUT", "/api/admin/branding/wall", string(jpegBytes(64, 64)), nil); r.StatusCode != 200 {
		t.Fatalf("wallpaper: %d", r.StatusCode)
	}
	var info struct {
		Name      string
		Logo      bool
		Wallpaper bool
	}
	jar := http.DefaultClient.Jar
	decode(t, h.anon(jar, "GET", "/api/branding", ""), &info)
	if info.Name != "Family Cloud" || info.Logo || !info.Wallpaper {
		t.Fatalf("branding: %+v", info)
	}
	r := h.anon(jar, "GET", "/branding/wall?v=1", "")
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/jpeg" || len(b) == 0 {
		t.Fatalf("wallpaper: %d %s", r.StatusCode, r.Header.Get("Content-Type"))
	}
	if r := h.anon(jar, "PUT", "/api/admin/branding", `{"name":"x"}`); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous change: %d", r.StatusCode)
	}
	h.do("DELETE", "/api/admin/branding/wall", "", nil).Body.Close()
	if r := h.anon(jar, "GET", "/branding/wall", ""); r.StatusCode != 404 {
		t.Fatalf("removed wallpaper: %d", r.StatusCode)
	}
	if r := h.do("PUT", "/api/admin/branding", `{"name":"`+strings.Repeat("x", 41)+`"}`, nil); r.StatusCode != 400 {
		t.Fatalf("long name: %d", r.StatusCode)
	}
}
