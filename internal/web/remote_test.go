package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/backup"
)

func req(remote string, hdr map[string]string) *http.Request {
	r := httptest.NewRequest("GET", "/api/admin/remote-check", nil)
	r.RemoteAddr = remote + ":5555"
	for k, v := range hdr {
		if k == "Host" {
			r.Host = v
			continue
		}
		r.Header.Set(k, v)
	}
	return r
}

func TestClientIPOnlyTrustsLocalProxies(t *testing.T) {
	s := &Server{}
	s.Cfg.TrustProxy = true
	cases := []struct {
		remote string
		hdr    map[string]string
		want   string
	}{
		// the proxy's own entry is the last one; anything before it can be faked by the visitor
		{"127.0.0.1", map[string]string{"X-Forwarded-For": "6.6.6.6, 100.101.102.103"}, "100.101.102.103"},
		{"172.18.0.3", map[string]string{"X-Forwarded-For": "1.2.3.4", "Cf-Connecting-Ip": "5.6.7.8"}, "5.6.7.8"},
		{"8.8.8.8", map[string]string{"X-Forwarded-For": "1.2.3.4", "Cf-Connecting-Ip": "5.6.7.8"}, "8.8.8.8"},
		{"192.168.1.20", map[string]string{"X-Forwarded-For": "garbage"}, "192.168.1.20"},
		{"192.168.1.20", nil, "192.168.1.20"},
	}
	for _, c := range cases {
		if got := s.clientIP(req(c.remote, c.hdr)); got != c.want {
			t.Errorf("%s %v: got %s, want %s", c.remote, c.hdr, got, c.want)
		}
	}
	if s.secure(req("8.8.8.8", map[string]string{"X-Forwarded-Proto": "https"})) {
		t.Error("X-Forwarded-Proto believed from a public address")
	}
	if !s.secure(req("172.18.0.3", map[string]string{"X-Forwarded-Proto": "https"})) {
		t.Error("X-Forwarded-Proto from the local proxy ignored")
	}
	s.Cfg.TrustProxy = false
	if got := s.clientIP(req("127.0.0.1", map[string]string{"X-Forwarded-For": "1.2.3.4"})); got != "127.0.0.1" {
		t.Errorf("trusted XFF with AV_TRUST_PROXY off: %s", got)
	}
}

func runRemoteCheck(t *testing.T, s *Server, r *http.Request) (via string, levels map[string]string) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleRemoteCheck(rec, r)
	var out struct {
		Via    string        `json:"via"`
		Checks []remoteCheck `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	levels = map[string]string{}
	for _, c := range out.Checks {
		levels[c.Title] = c.Level
	}
	return out.Via, levels
}

func hasLevel(levels map[string]string, prefix, level string) bool {
	for t, l := range levels {
		if strings.HasPrefix(t, prefix) && l == level {
			return true
		}
	}
	return false
}

func TestRemoteCheck(t *testing.T) {
	s := &Server{}
	s.Cfg.TrustProxy = true

	// Tailscale serve: local peer, .ts.net host, forwarded https
	via, lv := runRemoteCheck(t, s, req("172.18.0.5", map[string]string{
		"Host": "aerovault.tail1234.ts.net", "X-Forwarded-For": "100.90.1.2", "X-Forwarded-Proto": "https",
		"Tailscale-User-Login": "me@example.com",
	}))
	if via != "tailscale" || !hasLevel(lv, "Encrypted, with a real certificate", "ok") || !hasLevel(lv, "Real visitor address", "ok") || !hasLevel(lv, "Sign-in cookie is secure", "ok") {
		t.Errorf("tailscale: %s %v", via, lv)
	}
	// Funnel makes it public
	_, lv = runRemoteCheck(t, s, req("172.18.0.5", map[string]string{"Host": "a.b.ts.net", "X-Forwarded-Proto": "https", "Tailscale-Funnel-Request": "?1"}))
	if !hasLevel(lv, "This came through Tailscale Funnel", "bad") {
		t.Errorf("funnel: %v", lv)
	}

	// Cloudflare Tunnel
	via, lv = runRemoteCheck(t, s, req("172.18.0.6", map[string]string{
		"Host": "cloud.example.com", "Cf-Ray": "abc", "Cf-Connecting-Ip": "203.0.113.9", "X-Forwarded-For": "203.0.113.9", "X-Forwarded-Proto": "https",
	}))
	if via != "cloudflare" || !hasLevel(lv, "Cloudflare allows 100 MB", "info") || !hasLevel(lv, "Encrypted", "ok") {
		t.Errorf("cloudflare: %s %v", via, lv)
	}

	// port forwarding: a public address straight in, over plain HTTP
	via, lv = runRemoteCheck(t, s, req("203.0.113.50", nil))
	if via != "internet" || !hasLevel(lv, "You reached AeroVault straight from the internet", "bad") || !hasLevel(lv, "Not encrypted", "bad") {
		t.Errorf("internet: %s %v", via, lv)
	}

	// home network
	via, lv = runRemoteCheck(t, s, req("192.168.1.20", nil))
	if via != "lan" || !hasLevel(lv, "Not encrypted", "info") {
		t.Errorf("lan: %s %v", via, lv)
	}

	// behind a proxy with AV_TRUST_PROXY off
	s.Cfg.TrustProxy = false
	_, lv = runRemoteCheck(t, s, req("172.18.0.6", map[string]string{"Cf-Ray": "x", "X-Forwarded-For": "203.0.113.9", "X-Forwarded-Proto": "https"}))
	if !hasLevel(lv, "AV_TRUST_PROXY is off", "bad") {
		t.Errorf("trust proxy off: %v", lv)
	}
}

func TestHTTPSRedirectSkipsProxiedRequests(t *testing.T) {
	s := &Server{}
	s.Cfg.TrustProxy = true
	s.Cfg.HTTPSPublicPort = "9999"
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	h := s.redirectHTTPS(ok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req("172.18.0.5", map[string]string{"X-Forwarded-Proto": "https", "Host": "a.b.ts.net"}))
	if rec.Code != 204 {
		t.Errorf("proxied request redirected: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req("192.168.1.20", map[string]string{"Host": "pi:8080"}))
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "https://pi:9999/api/admin/remote-check" {
		t.Errorf("direct request: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSpeedTestAndRemoteCheckAPI(t *testing.T) {
	h := newHarness(t)
	r := h.do("GET", "/api/admin/speedtest?bytes=3000000", "", nil)
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 || len(b) != 3000000 {
		t.Fatalf("download: %d %d", r.StatusCode, len(b))
	}
	var up struct{ Bytes int64 }
	decode(t, h.do("POST", "/api/admin/speedtest", strings.Repeat("x", 500000), nil), &up)
	if up.Bytes != 500000 {
		t.Fatalf("upload: %+v", up)
	}
	var rc struct{ Via string }
	decode(t, h.do("GET", "/api/admin/remote-check", "", nil), &rc)
	if rc.Via != "lan" {
		t.Fatalf("via %q", rc.Via)
	}
}

func TestSearchAPI(t *testing.T) {
	h := newHarness(t)
	for p, body := range map[string]string{"/Trips/Città 2024/a.jpg": "x", "/Docs/plan.md": "pack the passport", "/Docs/big.bin": strings.Repeat("z", 2<<20)} {
		h.do("PUT", "/api/files/content?path="+url.QueryEscape(p), body, nil)
	}
	var res struct {
		Items []struct {
			Path, Match, Snippet, Kind string
		}
		Total int
	}
	decode(t, h.do("GET", "/api/search?q=citta+2024", "", nil), &res)
	if res.Total != 2 || res.Items[0].Path != "/Trips/Città 2024" || res.Items[1].Kind != "image" {
		t.Fatalf("words: %+v", res)
	}
	decode(t, h.do("GET", "/api/search?q=passport&content=1", "", nil), &res)
	if res.Total != 1 || res.Items[0].Match != "content" || !strings.Contains(res.Items[0].Snippet, "passport") {
		t.Fatalf("content: %+v", res)
	}
	decode(t, h.do("GET", "/api/search?min=1048576", "", nil), &res)
	if res.Total != 1 || res.Items[0].Path != "/Docs/big.bin" {
		t.Fatalf("size: %+v", res)
	}
	decode(t, h.do("GET", "/api/search?type=folders&in=/Trips", "", nil), &res)
	if res.Total != 1 {
		t.Fatalf("folders in /Trips: %+v", res)
	}
	if r := h.do("GET", "/api/search?q=a&in=/nope", "", nil); r.StatusCode != 404 {
		t.Fatalf("missing folder: %d", r.StatusCode)
	}
}

func TestBackupRestoreCheckAPI(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/files/content?path=/doc.txt", "important", nil)
	name, err := h.s.Backups.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Snapshots []backup.Snapshot
	}
	decode(t, h.do("GET", "/api/admin/backups", "", nil), &list)
	if c := list.Snapshots[0].Check; c == nil || !c.OK || c.Read != 1 || c.Users != 1 {
		t.Fatalf("automatic check: %+v", c)
	}

	// damage the backup copy, run a full check through the API
	var uid string
	ents, _ := os.ReadDir(filepath.Join(h.s.Backups.BackupDir, name, "files"))
	uid = ents[0].Name()
	p := filepath.Join(h.s.Backups.BackupDir, name, "files", uid, "doc.txt")
	fi, _ := os.Stat(p)
	os.WriteFile(p, []byte("IMPORTANT"), 0o640)
	os.Chtimes(p, fi.ModTime(), fi.ModTime())
	if r := h.do("POST", "/api/admin/backups/"+name+"/check?full=1", "", nil); r.StatusCode != 202 {
		t.Fatalf("start check: %d", r.StatusCode)
	}
	if r := h.do("POST", "/api/admin/backups/../check", "", nil); r.StatusCode == 202 {
		t.Fatal("bad name accepted")
	}
	for i := 0; h.s.Backups.Running() && i < 200; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	decode(t, h.do("GET", "/api/admin/backups", "", nil), &list)
	if c := list.Snapshots[0].Check; c == nil || c.OK || !c.Full {
		t.Fatalf("damage not reported: %+v", c)
	}
	var health struct {
		Warnings []struct{ Level, Text string }
	}
	decode(t, h.do("GET", "/api/admin/health", "", nil), &health)
	found := false
	for _, w := range health.Warnings {
		found = found || (w.Level == "bad" && strings.Contains(w.Text, "restore check"))
	}
	if !found {
		t.Fatalf("health has no warning: %+v", health.Warnings)
	}
}
