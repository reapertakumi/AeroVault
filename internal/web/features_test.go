package web

import (
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/files"
)

func (h *harness) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(h.data, "files", "1", filepath.FromSlash(rel)))
	return err == nil
}

func TestTrashWebAndDAV(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/api/files/mkdir", `{"path":"/Docs"}`, nil)
	h.do("PUT", "/api/files/content?path=/Docs/a.txt", "aaaa", nil)
	h.do("PUT", "/api/files/content?path=/b.txt", "bb", nil)

	// Deleting moves to the trash and reports the items for Undo.
	var del struct{ Trashed []files.TrashItem }
	decode(t, h.do("POST", "/api/files/delete", `{"paths":["/Docs","/b.txt"]}`, nil), &del)
	if len(del.Trashed) != 2 || h.exists("/Docs") || h.exists("/b.txt") {
		t.Fatalf("delete: %+v", del.Trashed)
	}
	if del.Trashed[0].Size != 4 || !del.Trashed[0].IsDir {
		t.Fatalf("folder size/kind: %+v", del.Trashed[0])
	}
	// Trash still counts toward storage.
	var me struct{ UsedBytes, TrashBytes int64 }
	decode(t, h.do("GET", "/api/me", "", nil), &me)
	if me.UsedBytes != 6 || me.TrashBytes != 6 {
		t.Fatalf("usage %d trash %d", me.UsedBytes, me.TrashBytes)
	}

	// Undo: restore puts it back where it was.
	r := h.do("POST", "/api/trash/restore", `{"ids":["`+del.Trashed[0].ID+`"]}`, nil)
	r.Body.Close()
	if r.StatusCode != 200 || !h.exists("/Docs/a.txt") {
		t.Fatalf("restore: %d", r.StatusCode)
	}
	// Restoring onto a name that is taken again gets a "(restored)" name.
	h.do("PUT", "/api/files/content?path=/b.txt", "new", nil)
	var res struct{ Paths []string }
	decode(t, h.do("POST", "/api/trash/restore", `{"ids":["`+del.Trashed[1].ID+`"]}`, nil), &res)
	if len(res.Paths) != 1 || res.Paths[0] != "/b (restored).txt" || !h.exists("/b (restored).txt") {
		t.Fatalf("conflict restore: %+v", res.Paths)
	}

	// WebDAV DELETE goes to the trash too; macOS junk does not.
	h.dav("PUT", "/dav/c.txt", []byte("ccc"), nil)
	h.dav("PUT", "/dav/._c.txt", []byte("junk"), nil)
	if r := h.dav("DELETE", "/dav/c.txt", nil, nil); r.StatusCode != 204 {
		t.Fatalf("dav delete: %d", r.StatusCode)
	}
	h.dav("DELETE", "/dav/._c.txt", nil, nil)
	var list struct {
		Items []files.TrashItem
		Days  int
	}
	decode(t, h.do("GET", "/api/trash", "", nil), &list)
	if len(list.Items) != 1 || list.Items[0].Name != "c.txt" || list.Days != files.TrashDays {
		t.Fatalf("trash list: %+v", list.Items)
	}

	// Delete forever and empty.
	h.do("POST", "/api/files/delete", `{"paths":["/b.txt"]}`, nil)
	decode(t, h.do("POST", "/api/trash/empty", "", nil), &map[string]int{})
	decode(t, h.do("GET", "/api/trash", "", nil), &list)
	if len(list.Items) != 0 {
		t.Fatalf("after empty: %+v", list.Items)
	}
	ents, _ := os.ReadDir(filepath.Join(h.data, "trash", "1"))
	if len(ents) != 0 {
		t.Fatalf("trash folder not emptied: %d left", len(ents))
	}

	// Purge removes items older than the cutoff.
	h.do("PUT", "/api/files/content?path=/old.txt", "o", nil)
	h.do("POST", "/api/files/delete", `{"paths":["/old.txt"]}`, nil)
	h.s.Trash.Purge(time.Now().AddDate(0, 0, files.TrashDays+1))
	decode(t, h.do("GET", "/api/trash", "", nil), &list)
	if len(list.Items) != 0 {
		t.Fatal("purge kept an old item")
	}
}

func TestFolderStyleFollowsFolder(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/api/files/mkdir", `{"path":"/Trips"}`, nil)
	h.do("POST", "/api/files/mkdir", `{"path":"/Trips/Rome"}`, nil)
	style := func(dir, name string) files.Entry {
		var d struct{ Entries []files.Entry }
		decode(t, h.do("GET", "/api/files?path="+dir, "", nil), &d)
		for _, e := range d.Entries {
			if e.Name == name {
				return e
			}
		}
		t.Fatalf("%s not in %s", name, dir)
		return files.Entry{}
	}
	if r := h.do("POST", "/api/folders/style", `{"path":"/Trips/Rome","color":"#e5484d","icon":"plane"}`, nil); r.StatusCode != 200 {
		t.Fatalf("set style: %d", r.StatusCode)
	}
	if r := h.do("POST", "/api/folders/style", `{"path":"/Trips","color":"red"}`, nil); r.StatusCode != 400 {
		t.Fatalf("bad color accepted: %d", r.StatusCode)
	}
	if e := style("/Trips", "Rome"); e.Color != "#e5484d" || e.Icon != "plane" {
		t.Fatalf("listing: %+v", e)
	}
	// Rename the parent in the web UI: the child keeps its style.
	h.do("POST", "/api/files/move", `{"from":"/Trips","to":"/Travel"}`, nil)
	if e := style("/Travel", "Rome"); e.Icon != "plane" {
		t.Fatalf("after rename: %+v", e)
	}
	// Move over WebDAV.
	if r := h.dav("MOVE", "/dav/Travel/Rome/", nil, map[string]string{"Destination": h.srv.URL + "/dav/Roma/"}); r.StatusCode != 201 {
		t.Fatalf("dav move: %d", r.StatusCode)
	}
	if e := style("/", "Roma"); e.Color != "#e5484d" {
		t.Fatalf("after dav move: %+v", e)
	}
	// Trash and restore keep it; a new folder with the old name does not inherit it.
	var del struct{ Trashed []files.TrashItem }
	decode(t, h.do("POST", "/api/files/delete", `{"paths":["/Roma"]}`, nil), &del)
	h.do("POST", "/api/files/mkdir", `{"path":"/Roma"}`, nil)
	if e := style("/", "Roma"); e.Color != "" {
		t.Fatalf("new folder inherited style: %+v", e)
	}
	h.do("POST", "/api/trash/restore", `{"ids":["`+del.Trashed[0].ID+`"]}`, nil)
	if e := style("/", "Roma (restored)"); e.Icon != "plane" {
		t.Fatalf("after restore: %+v", e)
	}
	// Clearing the style.
	h.do("POST", "/api/folders/style", `{"path":"/Roma (restored)","color":"","icon":""}`, nil)
	if e := style("/", "Roma (restored)"); e.Color != "" || e.Icon != "" {
		t.Fatalf("after clear: %+v", e)
	}
}

func TestPrefs(t *testing.T) {
	h := newHarness(t)
	if r := h.do("PUT", "/api/me/prefs", `{"theme":"light","accent":"#30a46c"}`, nil); r.StatusCode != 200 {
		t.Fatalf("save prefs: %d", r.StatusCode)
	}
	if r := h.do("PUT", "/api/me/prefs", `["not","an","object"]`, map[string]string{"Content-Type": "application/json"}); r.StatusCode != 400 {
		t.Fatalf("array accepted: %d", r.StatusCode)
	}
	var me struct{ Prefs map[string]string }
	decode(t, h.do("GET", "/api/me", "", nil), &me)
	if me.Prefs["theme"] != "light" || me.Prefs["accent"] != "#30a46c" {
		t.Fatalf("prefs: %+v", me.Prefs)
	}
}

func TestSelfSignedCert(t *testing.T) {
	dir := t.TempDir()
	s := &Server{}
	s.Cfg.DataDir = dir
	s.Cfg.TLSHosts = []string{"192.168.1.50", "raspberrypi.local"}
	certFile, keyFile, self, err := s.certFiles()
	if err != nil || !self {
		t.Fatal(err)
	}
	if _, err := loadTLS(certFile, keyFile); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(certFile)
	blk, _ := pem.Decode(b)
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(c.DNSNames, "raspberrypi.local") || !slices.ContainsFunc(c.IPAddresses, net.ParseIP("192.168.1.50").Equal) {
		t.Fatalf("SANs: %v %v", c.DNSNames, c.IPAddresses)
	}
	// Same hosts: kept. A new host: remade.
	fi1, _ := os.Stat(certFile)
	time.Sleep(10 * time.Millisecond)
	s.certFiles()
	if fi2, _ := os.Stat(certFile); !fi2.ModTime().Equal(fi1.ModTime()) {
		t.Fatal("certificate remade although hosts did not change")
	}
	s.Cfg.TLSHosts = append(s.Cfg.TLSHosts, "vault.lan")
	s.certFiles()
	if certCovers(certFile, s.Cfg.TLSHosts) == false {
		t.Fatal("certificate not remade for the new host")
	}
	// Download for installing on devices.
	s.certPath = certFile
	rec := &recorder{header: http.Header{}}
	s.handleCert(rec, nil)
	if rec.code != 0 && rec.code != 200 || len(rec.body) == 0 {
		t.Fatalf("cert download: %d", rec.code)
	}
}

type recorder struct {
	header http.Header
	code   int
	body   []byte
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) WriteHeader(c int)           { r.code = c }
func (r *recorder) Write(b []byte) (int, error) { r.body = append(r.body, b...); return len(b), nil }
