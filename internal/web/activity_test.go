package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestActivityLog(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/files/content?path=/a/one.txt", "1", nil).Body.Close()
	h.do("POST", "/api/files/move", `{"from":"/a/one.txt","to":"/a/two.txt"}`, nil).Body.Close()
	h.do("POST", "/api/files/delete", `{"paths":["/a/two.txt"]}`, nil).Body.Close()
	h.dav("PUT", "/dav/a/dav.txt", []byte("x"), nil)
	h.dav("PUT", "/dav/a/~$lock.docx", []byte("x"), nil)
	h.s.Activity.Flush()
	var res struct {
		Items []struct{ Action, Path, To, Device string }
	}
	decode(t, h.do("GET", "/api/activity", "", nil), &res)
	got := []string{}
	for _, e := range res.Items {
		got = append(got, e.Action+" "+e.Path+" "+e.To)
	}
	want := []string{"upload /a/dav.txt ", "trash /a/two.txt ", "rename /a/one.txt /a/two.txt", "upload /a/one.txt "}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %q, want %q", i, got[i], want[i])
		}
	}
	if !strings.HasPrefix(res.Items[0].Device, "WebDAV · ") {
		t.Errorf("device %q", res.Items[0].Device)
	}
	decode(t, h.do("GET", "/api/activity?q=dav.txt", "", nil), &res)
	if len(res.Items) != 1 {
		t.Errorf("filter: %d", len(res.Items))
	}
	if r := h.do("GET", "/api/activity?all=1", "", nil); r.StatusCode != http.StatusOK {
		t.Errorf("all: %d", r.StatusCode)
	}
}
