package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/reapertakumi/aerovault/internal/files"
)

// blockHash is ContentHash written out the way the browser computes it.
func blockHash(b []byte) string {
	var cat []byte
	for off := 0; off < len(b); off += files.HashBlock {
		end := min(off+files.HashBlock, len(b))
		h := sha256.Sum256(b[off:end])
		cat = append(cat, h[:]...)
	}
	h := sha256.Sum256(cat)
	return hex.EncodeToString(h[:])
}

func TestHashesAndTree(t *testing.T) {
	h := newHarness(t)
	big := bytes.Repeat([]byte("0123456789abcdef"), (files.HashBlock+1000)/16)
	for p, body := range map[string]string{"/v/a.txt": "hello", "/v/sub/big.bin": string(big), "/v/empty": ""} {
		if r := h.do("PUT", "/api/files/content?path="+p, body, nil); r.StatusCode >= 300 {
			t.Fatalf("put %s: %d", p, r.StatusCode)
		}
	}
	var res struct {
		Items []struct {
			Path, Hash string
			Size       int64
			Missing    bool
		}
	}
	decode(t, h.do("POST", "/api/files/hashes", `{"paths":["/v/a.txt","/v/sub/big.bin","/v/empty","/v/nope","/v/sub"]}`, nil), &res)
	want := []string{blockHash([]byte("hello")), blockHash(big), blockHash(nil)}
	for i, w := range want {
		if res.Items[i].Hash != w {
			t.Errorf("%s: hash %s, want %s", res.Items[i].Path, res.Items[i].Hash, w)
		}
	}
	if res.Items[1].Size != int64(len(big)) {
		t.Errorf("size %d", res.Items[1].Size)
	}
	if !res.Items[3].Missing || !res.Items[4].Missing {
		t.Errorf("missing file / folder not reported: %+v", res.Items[3:])
	}
	// same again
	var again struct{ Items []struct{ Hash string } }
	decode(t, h.do("POST", "/api/files/hashes", `{"paths":["/v/sub/big.bin"]}`, nil), &again)
	if again.Items[0].Hash != want[1] {
		t.Error("hash differs the second time")
	}
	if r := h.do("POST", "/api/files/hashes", `{"paths":["/../etc/passwd"]}`, nil); r.StatusCode != 200 {
		t.Errorf("bad path: %d", r.StatusCode)
	}

	var tree struct {
		Files []struct {
			Path  string
			Size  int64
			MTime int64
		}
	}
	decode(t, h.do("GET", "/api/files/tree?path=/v", "", nil), &tree)
	got := map[string]int64{}
	for _, f := range tree.Files {
		got[f.Path] = f.Size
	}
	if len(got) != 3 || got["a.txt"] != 5 || got["sub/big.bin"] != int64(len(big)) {
		t.Errorf("tree: %v", got)
	}
}
