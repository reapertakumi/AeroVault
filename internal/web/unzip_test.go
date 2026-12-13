package web

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestUnzip(t *testing.T) {
	if len(cp437) != 128 {
		t.Fatalf("cp437 has %d runes", len(cp437))
	}
	h := newHarness(t)
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	add := func(name, data string) {
		w, _ := zw.Create(name)
		io.WriteString(w, data)
	}
	add("docs/a.txt", "alpha")
	add("../../evil.txt", "nope")
	add("/abs.txt", "abs")
	add("__MACOSX/._a.txt", "junk")
	add("docs/sub/b.txt", "bee")
	zw.Close()
	h.do("PUT", "/api/files/content?path=/in/pack.zip", b.String(), nil).Body.Close()
	h.do("PUT", "/api/files/content?path=/in/pack/keep.txt", "existing", nil).Body.Close()

	var res struct {
		Folder  string
		Files   int
		Skipped int
	}
	decode(t, h.do("POST", "/api/files/unzip", `{"path":"/in/pack.zip"}`, nil), &res)
	if res.Folder != "/in/pack (2)" || res.Files != 4 || res.Skipped != 1 {
		t.Fatalf("result %+v", res)
	}
	r := h.do("GET", "/api/files/content?path=/in/pack%20(2)/docs/sub/b.txt", "", nil)
	if got, _ := io.ReadAll(r.Body); string(got) != "bee" {
		t.Fatalf("b.txt %q", got)
	}
	// ../../evil.txt lands inside the new folder, never outside the user's files
	if r := h.do("GET", "/api/files/content?path=/evil.txt", "", nil); r.StatusCode == 200 {
		t.Fatal("zip slip")
	}
	if r := h.do("GET", "/api/files/content?path=/in/pack%20(2)/evil.txt", "", nil); r.StatusCode != 200 {
		t.Fatalf("evil.txt kept inside: %d", r.StatusCode)
	}

	// a zip that lies about its size
	var bomb bytes.Buffer
	zw = zip.NewWriter(&bomb)
	hdr := &zip.FileHeader{Name: "big.txt", Method: zip.Store}
	w, _ := zw.CreateRaw(&zip.FileHeader{Name: hdr.Name, Method: zip.Store, CompressedSize64: 10, UncompressedSize64: 3, CRC32: 0})
	w.Write([]byte(strings.Repeat("x", 10)))
	zw.Close()
	h.do("PUT", "/api/files/content?path=/bomb.zip", bomb.String(), nil).Body.Close()
	if r := h.do("POST", "/api/files/unzip", `{"path":"/bomb.zip"}`, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("lying zip: %d", r.StatusCode)
	}
	if r := h.do("GET", "/api/files?path=/bomb", "", nil); r.StatusCode == 200 {
		t.Fatal("left a half-extracted folder")
	}
}
