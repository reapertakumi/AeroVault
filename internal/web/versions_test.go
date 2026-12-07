package web

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/files"
)

func (h *harness) versions(p string) []files.Version {
	h.t.Helper()
	var d struct{ Items []files.Version }
	decode(h.t, h.do("GET", "/api/versions?path="+p, "", nil), &d)
	return d.Items
}

func (h *harness) read(rel string) string {
	b, _ := os.ReadFile(filepath.Join(h.data, "files", "1", filepath.FromSlash(rel)))
	return string(b)
}

func TestVersionsAllWritePaths(t *testing.T) {
	h := newHarness(t)
	// web PUT
	for _, c := range []string{"one", "two", "three"} {
		h.do("PUT", "/api/files/content?overwrite=1&path=/doc.txt", c, nil).Body.Close()
	}
	v := h.versions("/doc.txt")
	if len(v) != 2 || v[0].Size != 3 || v[1].Size != 3 {
		t.Fatalf("web versions: %+v", v)
	}
	// listing shows the count
	var d struct{ Entries []files.Entry }
	decode(t, h.do("GET", "/api/files?path=/", "", nil), &d)
	if d.Entries[0].Versions != 2 {
		t.Fatalf("entry count: %+v", d.Entries)
	}
	// content of a version
	r := h.do("GET", "/api/versions/"+v[0].ID+"/content?download=1", "", nil)
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if string(b) != "two" || !strings.Contains(r.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("content %q %s", b, r.Header.Get("Content-Disposition"))
	}
	// restore: "one" comes back, "three" becomes a version
	h.do("POST", "/api/versions/"+v[1].ID+"/restore", "", nil).Body.Close()
	if got := h.read("/doc.txt"); got != "one" {
		t.Fatalf("after restore: %q", got)
	}
	if v = h.versions("/doc.txt"); len(v) != 2 {
		t.Fatalf("after restore versions: %+v", v)
	}

	// WebDAV PUT over a file
	h.dav("PUT", "/dav/sheet.csv", []byte("a,b"), nil)
	h.dav("PUT", "/dav/sheet.csv", []byte(""), nil) // Finder and Explorer write an empty file first
	h.dav("PUT", "/dav/sheet.csv", []byte("a,b,c"), nil)
	if v := h.versions("/sheet.csv"); len(v) != 1 || v[0].Size != 3 {
		t.Fatalf("dav put versions: %+v", v)
	}
	// Save-by-rename: MOVE a temp file over the original keeps a version, not a trash item
	h.dav("PUT", "/dav/~sheet.tmp", []byte("new!"), nil)
	if r := h.dav("MOVE", "/dav/~sheet.tmp", nil, map[string]string{"Destination": h.srv.URL + "/dav/sheet.csv"}); r.StatusCode/100 != 2 {
		t.Fatalf("dav move: %d", r.StatusCode)
	}
	if v := h.versions("/sheet.csv"); len(v) != 2 || h.read("/sheet.csv") != "new!" {
		t.Fatalf("save-by-rename: %+v %q", v, h.read("/sheet.csv"))
	}
	var tr struct{ Items []files.TrashItem }
	decode(t, h.do("GET", "/api/trash", "", nil), &tr)
	if len(tr.Items) != 0 {
		t.Fatalf("overwrite went to trash: %+v", tr.Items)
	}

	// Renaming keeps versions, over the web and WebDAV
	h.do("POST", "/api/files/mkdir", `{"path":"/Work"}`, nil).Body.Close()
	h.do("POST", "/api/files/move", `{"from":"/sheet.csv","to":"/Work/sheet.csv"}`, nil).Body.Close()
	h.dav("MOVE", "/dav/Work/", nil, map[string]string{"Destination": h.srv.URL + "/dav/Office/"})
	if v := h.versions("/Office/sheet.csv"); len(v) != 2 {
		t.Fatalf("versions did not follow the moves: %+v", v)
	}

	// Chunked upload with overwrite
	var up struct{ ID string }
	decode(t, h.do("POST", "/api/uploads", `{"path":"/doc.txt","size":4,"overwrite":true}`, nil), &up)
	h.do("PUT", "/api/uploads/"+up.ID+"?offset=0", "four", nil).Body.Close()
	if r := h.do("POST", "/api/uploads/"+up.ID+"/finish?overwrite=1", "", nil); r.StatusCode != 200 {
		t.Fatalf("finish: %d", r.StatusCode)
	}
	if v := h.versions("/doc.txt"); len(v) != 3 || h.read("/doc.txt") != "four" {
		t.Fatalf("upload versions: %+v", v)
	}

	// Usage counts versions
	var me struct{ UsedBytes int64 }
	decode(t, h.do("GET", "/api/me", "", nil), &me)
	if me.UsedBytes < 20 {
		t.Fatalf("usage %d", me.UsedBytes)
	}
}

func TestRetentionSettings(t *testing.T) {
	h := newHarness(t)
	var r files.Retention
	decode(t, h.do("GET", "/api/me/retention", "", nil), &r)
	if r != files.DefaultRetention {
		t.Fatalf("default: %+v", r)
	}
	for i := 0; i < 5; i++ {
		h.do("PUT", "/api/files/content?overwrite=1&path=/a.txt", strings.Repeat("x", i+1), nil).Body.Close()
	}
	if v := h.versions("/a.txt"); len(v) != 4 {
		t.Fatalf("before: %d", len(v))
	}
	// Lowering Keep applies at once
	if r := h.do("PUT", "/api/me/retention", `{"mode":"simple","keep":2,"days":0,"trashDays":7}`, nil); r.StatusCode != 200 {
		t.Fatalf("set: %d", r.StatusCode)
	}
	if v := h.versions("/a.txt"); len(v) != 2 || v[0].Size != 4 {
		t.Fatalf("keep 2: %+v", v)
	}
	var tl struct{ Days int }
	decode(t, h.do("GET", "/api/trash", "", nil), &tl)
	if tl.Days != 7 {
		t.Fatalf("trash days %d", tl.Days)
	}
	// Off: no new versions
	h.do("PUT", "/api/me/retention", `{"mode":"off","keep":2,"days":0,"trashDays":7}`, nil).Body.Close()
	h.do("PUT", "/api/files/content?overwrite=1&path=/b.txt", "1", nil).Body.Close()
	h.do("PUT", "/api/files/content?overwrite=1&path=/b.txt", "2", nil).Body.Close()
	if v := h.versions("/b.txt"); len(v) != 0 {
		t.Fatalf("off kept %+v", v)
	}
	if r := h.do("PUT", "/api/me/retention", `{"mode":"weird","keep":2,"days":0,"trashDays":7}`, nil); r.StatusCode != 400 {
		t.Fatalf("bad mode: %d", r.StatusCode)
	}
	// Delete all
	var del struct{ Deleted int }
	decode(t, h.do("POST", "/api/versions/delete-all", "", nil), &del)
	if del.Deleted != 2 || len(h.versions("/a.txt")) != 0 {
		t.Fatalf("delete all: %+v", del)
	}
	// Trash days 0 keeps trash forever
	h.do("PUT", "/api/me/retention", `{"mode":"simple","keep":2,"days":0,"trashDays":0}`, nil).Body.Close()
	h.do("POST", "/api/files/delete", `{"paths":["/b.txt"]}`, nil).Body.Close()
	h.s.Trash.Purge(h.now().AddDate(5, 0, 0))
	var tr struct{ Items []files.TrashItem }
	decode(t, h.do("GET", "/api/trash", "", nil), &tr)
	if len(tr.Items) != 1 {
		t.Fatal("trash with 0 days was purged")
	}
}

func TestStorageAndDuplicates(t *testing.T) {
	h := newHarness(t)
	big := strings.Repeat("v", 5000)
	h.do("PUT", "/api/files/content?overwrite=1&path=/clip.mp4", big, nil).Body.Close()
	h.do("PUT", "/api/files/content?overwrite=1&path=/Copies/clip%20copy.mp4", big, nil).Body.Close()
	h.do("PUT", "/api/files/content?overwrite=1&path=/pic.jpg", strings.Repeat("p", 2000), nil).Body.Close()
	h.do("PUT", "/api/files/content?overwrite=1&path=/same-size.jpg", strings.Repeat("q", 2000), nil).Body.Close()
	h.do("PUT", "/api/files/content?overwrite=1&path=/notes.md", "hi", nil).Body.Close()
	var st struct {
		Breakdown files.Breakdown
		UsedBytes int64
		DiskFree  int64
	}
	decode(t, h.do("GET", "/api/storage", "", nil), &st)
	cat := map[string]files.CategoryStat{}
	for _, c := range st.Breakdown.Categories {
		cat[c.Name] = c
	}
	if cat["videos"].Bytes != 10000 || cat["photos"].Files != 2 || cat["documents"].Bytes != 2 || st.Breakdown.Folders != 1 {
		t.Fatalf("breakdown: %+v", st.Breakdown)
	}
	if st.Breakdown.Largest[0].Size != 5000 || st.DiskFree == 0 {
		t.Fatalf("largest/disk: %+v %d", st.Breakdown.Largest, st.DiskFree)
	}
	var dup struct {
		Groups []files.DupGroup
		Wasted int64
	}
	decode(t, h.do("GET", "/api/storage/duplicates", "", nil), &dup)
	if len(dup.Groups) != 1 || dup.Wasted != 5000 || dup.Groups[0].Files[0].Path != "/Copies/clip copy.mp4" {
		t.Fatalf("duplicates: %+v", dup)
	}
}

func TestHealth(t *testing.T) {
	h := newHarness(t)
	var d struct {
		Report struct {
			CPU    struct{ Cores int }
			Memory struct{ ProcessRSS int64 }
			Disks  []struct{ Total int64 }
		}
		Warnings []struct{ Level, Text string }
		Users    int
	}
	decode(t, h.do("GET", "/api/admin/health", "", nil), &d)
	if d.Report.CPU.Cores == 0 || d.Users != 1 || len(d.Report.Disks) != 1 {
		t.Fatalf("health: %+v", d)
	}
}

func (h *harness) now() time.Time { return time.Now() }
