package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const cur = "0123456789abcdef0123456789abcdef01234567"

func server(t *testing.T, status string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/me/av/releases/latest":
			w.Write([]byte(`{"tag_name":"v1.3.0"}`))
		case strings.HasPrefix(r.URL.Path, "/repos/me/av/compare/"+cur+"..."):
			if status == "identical" {
				w.Write([]byte(`{"status":"identical","ahead_by":0,"commits":[]}`))
				return
			}
			w.Write([]byte(`{"status":"` + status + `","ahead_by":2,"html_url":"https://github.com/me/av/compare/x",
			"commits":[{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","commit":{"message":"Older change\n\nbody","author":{"date":"2026-12-01T10:00:00Z"}}},
			{"sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","commit":{"message":"Newer change","author":{"date":"2026-12-02T10:00:00Z"}}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestCheckBehind(t *testing.T) {
	ts := server(t, "ahead")
	defer ts.Close()
	c := New("me/av", "main-"+cur, true)
	c.API = ts.URL
	i := c.Check(context.Background())
	if i.Error != "" || !i.Available() || i.Behind != 2 || i.Latest != "bbbbbbb" || i.Current != "main-0123456" {
		t.Fatalf("%+v", i)
	}
	if len(i.Commits) != 2 || i.Commits[0].Message != "Newer change" || i.Commits[1].Message != "Older change" {
		t.Fatalf("commits %+v", i.Commits)
	}
}

func TestCheckUpToDate(t *testing.T) {
	ts := server(t, "identical")
	defer ts.Close()
	c := New("me/av", "main-"+cur, true)
	c.API = ts.URL
	if i := c.Check(context.Background()); i.Available() || i.Error != "" || i.Latest != "0123456" {
		t.Fatalf("%+v", i)
	}
}

func TestCheckTag(t *testing.T) {
	ts := server(t, "ahead")
	defer ts.Close()
	c := New("me/av", "v1.2.0-"+cur, true)
	c.API = ts.URL
	if i := c.Check(context.Background()); !i.Available() || i.Latest != "v1.3.0" || i.Track != "releases" {
		t.Fatalf("%+v", i)
	}
}

func TestCheckErrors(t *testing.T) {
	if i := New("me/av", "dev", true).Check(context.Background()); i.Enabled || i.Error == "" {
		t.Fatalf("dev build: %+v", i)
	}
	if i := New("me/av", "main-"+cur, false).Info(); i.Enabled {
		t.Fatalf("off: %+v", i)
	}
	ts := server(t, "ahead")
	defer ts.Close()
	c := New("other/repo", "main-"+cur, true)
	c.API = ts.URL
	if i := c.Check(context.Background()); i.Available() || !strings.Contains(i.Error, "does not know") {
		t.Fatalf("unknown repo: %+v", i)
	}
}
