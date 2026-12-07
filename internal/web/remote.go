package web

import (
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- Admin → Access from outside: a check of how this very request got here ----

type remoteCheck struct {
	Level  string `json:"level"` // ok, info, warn, bad
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

// connection works out how the request reached AeroVault.
func (s *Server) connection(r *http.Request) (via, client string) {
	client = s.clientIP(r)
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	cip := net.ParseIP(client)
	switch {
	case r.Header.Get("Cf-Ray") != "" || r.Header.Get("Cf-Connecting-Ip") != "":
		return "cloudflare", client
	case r.Header.Get("Tailscale-User-Login") != "" || strings.HasSuffix(host, ".ts.net") || (cip != nil && cgnat.Contains(cip)):
		return "tailscale", client
	case r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Proto") != "":
		return "proxy", client
	case isLocalIP(net.ParseIP(peerIP(r))):
		return "lan", client
	}
	return "internet", client
}

func (s *Server) handleRemoteCheck(w http.ResponseWriter, r *http.Request) {
	via, client := s.connection(r)
	proxied := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Proto") != "" || r.Header.Get("Cf-Connecting-Ip") != ""
	https := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	var checks []remoteCheck
	add := func(level, title, detail string) { checks = append(checks, remoteCheck{level, title, detail}) }

	switch via {
	case "lan":
		add("info", "You are on your home network ("+client+")",
			"To test access from outside, turn off Wi-Fi on your phone, open your Tailscale or Cloudflare address and run this check again.")
	case "tailscale":
		who := r.Header.Get("Tailscale-User-Login")
		d := "Only devices signed in to your Tailscale network can reach this address. Nothing is open on your router."
		if who != "" {
			d = "Signed in to Tailscale as " + who + ". " + d
		}
		add("ok", "Connected through Tailscale ("+client+")", d)
		if r.Header.Get("Tailscale-Funnel-Request") != "" {
			add("bad", "This came through Tailscale Funnel", "Funnel puts AeroVault on the public internet. Turn it off (\"AllowFunnel\": false in serve.json) unless you really want that.")
		}
	case "cloudflare":
		add("ok", "Connected through Cloudflare Tunnel ("+client+")",
			"Your router has no open ports; Cloudflare forwards visitors to the Pi. Anyone who knows the address reaches the sign-in page, so use strong passwords, or put Cloudflare Access (email codes) in front.")
		add("info", "Cloudflare allows 100 MB per request",
			"Uploads in the web app are sent in 16 MB pieces, so they work. Copying files over 100 MB with WebDAV through Cloudflare fails: use Tailscale or your home network for that.")
	case "proxy":
		add("ok", "Connected through a reverse proxy ("+client+")", "")
	case "internet":
		add("bad", "You reached AeroVault straight from the internet ("+client+")",
			"A port on your router is forwarded to the Pi. That exposes it to every scanner on the internet. Remove the port forward and use Tailscale or Cloudflare Tunnel instead (see the guide below).")
	}

	switch {
	case https && via == "tailscale" && strings.HasSuffix(host, ".ts.net"):
		add("ok", "Encrypted, with a real certificate", "Tailscale got a Let's Encrypt certificate for "+host+", so browsers and phones trust it without warnings.")
	case https && via == "cloudflare":
		add("ok", "Encrypted, with a real certificate", "Cloudflare's certificate, trusted everywhere.")
	case https && r.TLS != nil && s.Cfg.TLSCert == "":
		lvl := "info"
		if via != "lan" {
			lvl = "warn"
		}
		add(lvl, "Encrypted, with AeroVault's own certificate", "Browsers warn until you trust it once (WebDAV page → certificate). Tailscale and Cloudflare give you a trusted one instead.")
	case https:
		add("ok", "Encrypted (HTTPS)", "")
	case via == "lan":
		add("info", "Not encrypted (plain HTTP)", "Fine at home. Windows WebDAV needs the HTTPS address.")
	case via == "tailscale":
		add("warn", "Not encrypted by AeroVault", "Tailscale encrypts the connection itself, but browsers treat the page as insecure. Use the tailscale profile in docker-compose.yml, which serves https://"+host+" with a real certificate.")
	default:
		add("bad", "Not encrypted", "Passwords and files travel in the clear. Use https:// (Tailscale or Cloudflare do this for you).")
	}

	switch {
	case proxied && !s.Cfg.TrustProxy:
		add("bad", "AV_TRUST_PROXY is off behind a proxy",
			"Every visitor looks like the proxy's address, so 5 wrong passwords from anyone lock everybody out for a while, and sign-in cookies may not be marked secure. Set AV_TRUST_PROXY: \"true\" in docker-compose.yml.")
	case proxied && !s.fromTrustedProxy(r):
		add("warn", "Forwarded headers ignored", "They came from "+peerIP(r)+", which is not on your network, so AeroVault did not believe them.")
	case proxied:
		add("ok", "Real visitor address seen", "Sign-in throttling works per visitor ("+client+").")
	}

	if s.secure(r) {
		add("ok", "Sign-in cookie is secure", "HttpOnly, SameSite=Strict, and only sent over HTTPS.")
	} else if via != "lan" {
		add("warn", "Sign-in cookie can travel over plain HTTP", "Open AeroVault with https://.")
	}
	add("ok", "Password guessing is throttled", "After 5 wrong passwords an address is locked out, doubling up to 15 minutes. WebDAV sign-ins count too.")
	add("info", "Two-factor sign-in is not available yet", "Use a long, unique password for every account.")

	worst := "ok"
	rank := map[string]int{"ok": 0, "info": 0, "warn": 1, "bad": 2}
	for _, c := range checks {
		if rank[c.Level] > rank[worst] {
			worst = c.Level
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"via": via, "client": client, "host": host, "https": https, "trustProxy": s.Cfg.TrustProxy,
		"checks": checks, "result": worst, "time": time.Now().Unix(),
	})
}

// ---- speed test: download and upload random bytes ----

const maxSpeedBytes = 64 << 20

var (
	speedOnce  sync.Once
	speedBlock []byte
)

func (s *Server) handleSpeedDown(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
	n = min(max(n, 0), maxSpeedBytes)
	speedOnce.Do(func() {
		speedBlock = make([]byte, 1<<20)
		for i := range speedBlock {
			speedBlock[i] = byte(rand.IntN(256)) // incompressible, so proxies can't shrink it
		}
	})
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.FormatInt(n, 10))
	for n > 0 {
		k := min(n, int64(len(speedBlock)))
		if _, err := w.Write(speedBlock[:k]); err != nil {
			return
		}
		n -= k
	}
}

func (s *Server) handleSpeedUp(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	n, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxSpeedBytes))
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "upload interrupted")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bytes": n, "ms": time.Since(start).Milliseconds()})
}
