package web

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/video"
)

func (h *harness) json(method, path, body string, want int) map[string]any {
	h.t.Helper()
	r := h.do(method, path, body, nil)
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != want {
		h.t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, b)
	}
	out := map[string]any{}
	json.Unmarshal(b, &out)
	return out
}

func TestCopy(t *testing.T) {
	h := newHarness(t)
	h.json("PUT", "/api/files/content?path=/a/one.txt&mtime=1700000000000", "hello", 201)
	h.json("PUT", "/api/files/content?path=/a/sub/two.txt", "two", 201)
	h.json("POST", "/api/files/mkdir", `{"path":"/b"}`, 201)

	if d := h.json("POST", "/api/files/copy", `{"from":"/a/one.txt","to":"/b"}`, 201); d["path"] != "/b/one.txt" {
		t.Fatal(d)
	}
	if d := h.json("POST", "/api/files/copy", `{"from":"/a/one.txt","to":"/a"}`, 201); d["path"] != "/a/one (2).txt" {
		t.Fatal(d)
	}
	h.json("POST", "/api/files/copy", `{"from":"/a","to":"/b"}`, 201)
	root := filepath.Join(h.data, "files", "1")
	for _, p := range []string{"b/one.txt", "b/a/one.txt", "b/a/sub/two.txt", "a/sub/two.txt"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Error(err)
		}
	}
	if fi, err := os.Stat(filepath.Join(root, "b/one.txt")); err != nil || fi.ModTime().Unix() != 1700000000 {
		t.Error("the date was not kept", err)
	}
	h.json("POST", "/api/files/copy", `{"from":"/a","to":"/a/sub"}`, 400)
	h.json("POST", "/api/files/copy", `{"from":"/","to":"/b"}`, 400)
	h.json("POST", "/api/files/copy", `{"from":"/none","to":"/b"}`, 404)
	h.json("POST", "/api/files/copy", `{"from":"/a","to":"/none"}`, 400)
	h.json("POST", "/api/files/copy", `{"from":"/a/../../2","to":"/b"}`, 404)
	if left, _ := os.ReadDir(filepath.Join(h.data, "tmp")); len(left) != 0 {
		t.Error("temporary files left")
	}
}

func TestVideoWithoutFFmpeg(t *testing.T) {
	h := newHarness(t)
	h.json("PUT", "/api/files/content?path=/v.mp4", "x", 201)
	h.json("GET", "/api/video?path=/v.mp4", "", 501)
	h.json("POST", "/api/video/play?path=/v.mp4", "", 501)
	h.json("GET", "/api/video/play?path=/v.mp4", "", 404)
	h.json("GET", "/api/video/jobs/x", "", 404)
	h.json("DELETE", "/api/video/jobs/x", "", 404)
	h.json("POST", "/api/video/edit", `{"path":"/v.mp4","start":1}`, 501)
}

func TestVideoEdit(t *testing.T) {
	h := newHarness(t)
	h.s.Video = video.New(filepath.Join(h.data, "playable"), filepath.Join(h.data, "tmp"))
	if !h.s.Video.OK() {
		t.Skip("no ffmpeg here")
	}
	abs := filepath.Join(h.data, "files", "1", "v.mp4")
	os.MkdirAll(filepath.Dir(abs), 0o750)
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=320x240:r=30:d=4", "-c:v", "libx264", "-pix_fmt", "yuv420p", abs).CombinedOutput(); err != nil {
		t.Skipf("can't make a test film: %v %s", err, out)
	}
	day := time.Unix(1700000000, 0)
	os.Chtimes(abs, day, day)
	run := func(body string) map[string]any {
		t.Helper()
		d := h.json("POST", "/api/video/edit", body, 202)
		for i := 0; i < 400; i++ {
			d = h.json("GET", "/api/video/jobs/"+d["id"].(string), "", 200)
			if d["state"] == "done" || d["state"] == "failed" {
				return d
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("never finished")
		return nil
	}
	d := run(`{"path":"/v.mp4","start":1,"end":3}`)
	if d["state"] != "done" || d["result"].(map[string]any)["path"] != "/v (edited).mp4" {
		t.Fatal(d)
	}
	d = run(`{"path":"/v.mp4","start":1,"end":3,"overwrite":true}`)
	if d["state"] != "done" || d["result"].(map[string]any)["path"] != "/v.mp4" {
		t.Fatal(d)
	}
	if fi, _ := os.Stat(abs); fi.ModTime().Unix() != 1700000001 {
		t.Error("date not kept:", fi.ModTime())
	}
	r := h.do("GET", "/api/versions?path=/v.mp4", "", nil)
	b, _ := io.ReadAll(r.Body)
	if !strings.Contains(string(b), `"id"`) {
		t.Error("the old one is not under Versions:", string(b))
	}
	h.json("POST", "/api/video/edit", `{"path":"/v.mp4","start":3,"end":1}`, 400)
	h.json("POST", "/api/video/edit", `{"path":"/v.mp4","captions":[{"png":"aGk=","from":0,"to":1}]}`, 400)
	if r := h.do("GET", "/api/video?path=/v.mp4", "", nil); r.StatusCode != http.StatusOK {
		t.Error(r.StatusCode)
	}
}
