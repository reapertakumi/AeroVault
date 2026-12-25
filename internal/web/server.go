// Package web wires the HTTP API, WebDAV and the embedded web UI together.
package web

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/alerts"
	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/autosort"
	"github.com/reapertakumi/aerovault/internal/backup"
	"github.com/reapertakumi/aerovault/internal/branding"
	"github.com/reapertakumi/aerovault/internal/config"
	"github.com/reapertakumi/aerovault/internal/dav"
	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/guard"
	"github.com/reapertakumi/aerovault/internal/health"
	"github.com/reapertakumi/aerovault/internal/offsite"
	"github.com/reapertakumi/aerovault/internal/photos"
	"github.com/reapertakumi/aerovault/internal/shares"
	"github.com/reapertakumi/aerovault/internal/tags"
	"github.com/reapertakumi/aerovault/internal/thumbs"
	"github.com/reapertakumi/aerovault/internal/update"
	"github.com/reapertakumi/aerovault/internal/video"
)

//go:embed static
var staticFS embed.FS

const cookieName = "av_session"

type Server struct {
	Cfg     config.Config
	Store   *auth.Store
	Files   *files.Service
	Uploads *files.Uploads
	Backups *backup.Manager
	Limiter *auth.Limiter
	Thumbs  *thumbs.Service
	Trash   *files.Trash
	Styles  *files.Styles

	Versions *files.Versions
	Dups     *files.Duplicates
	Health   *health.Monitor
	Updates  *update.Checker
	Version  string
	Release  string // like 1.0.0
	Hashes   *files.Hashes
	Activity *activity.Log
	Shares   *shares.Store
	Alerts   *alerts.Alerts
	Guard    *guard.Guard
	Offsite  *offsite.Service
	Photos   *photos.Store
	Tags     *tags.Store
	Brand    *branding.Store
	Rules    *autosort.Store
	Video    *video.Service // nil or without ffmpeg: videos are left as they are
	Sorter   *sorter        // made by Handler when Rules is set

	sftpOn   bool   // the SFTP server is listening
	certPath string // self-signed or own HTTPS certificate, "" when HTTPS is off
}

type ctxKey struct{}

func userFrom(r *http.Request) *auth.User { return r.Context().Value(ctxKey{}).(*auth.User) }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	if s.Guard != nil {
		s.Guard.Tripped = s.guardTripped
	}
	if s.Alerts != nil {
		s.Store.OnLogin = s.onLogin
	}
	if s.Tags != nil {
		s.Trash.Follow = func(userID int64, from, to string) {
			s.Tags.Move(userID, from, to)
			if s.Photos != nil {
				s.Photos.Move(userID, from, to)
			}
		}
		s.Trash.Drop = func(userID int64, key string) {
			s.Tags.Gone(userID, key)
			if s.Photos != nil {
				s.Photos.Gone(userID, key)
			}
		}
	}
	if s.Rules != nil && s.Sorter == nil {
		s.Sorter = newSorter(s)
	}
	if s.Video.OK() {
		s.Thumbs.Poster = func(abs string) ([]byte, error) {
			b, err := s.Video.Poster(abs)
			if errors.Is(err, video.ErrLater) {
				err = thumbs.ErrLater
			}
			return b, err
		}
	}
	static, _ := fs.Sub(staticFS, "static")
	assets := newAssetStore(static)

	// Pages and assets
	mux.HandleFunc("GET /{$}", s.page(assets, "index.html", true))
	mux.HandleFunc("GET /login", s.page(assets, "login.html", false))
	mux.Handle("GET /assets/", assets.handler())
	mux.HandleFunc("GET /s/{token}", s.page(assets, "share.html", false))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })

	// Public auth API
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/login/2fa", s.handleLogin2FA)
	mux.HandleFunc("POST /api/login/passkey/begin", s.handlePasskeyLoginBegin)
	mux.HandleFunc("POST /api/login/passkey/finish", s.handlePasskeyLoginFinish)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/tls/cert", s.handleCert)
	mux.HandleFunc("GET /api/branding", s.handleBranding)
	mux.HandleFunc("GET /branding/{which}", s.handleBrandingPicture)

	// Share links (anyone with the link; the handlers check access)
	mux.HandleFunc("GET /api/s/{token}", s.handleShareMeta)
	mux.HandleFunc("POST /api/s/{token}/unlock", s.handleShareUnlock)
	mux.HandleFunc("GET /api/s/{token}/list", s.handleShareList)
	mux.HandleFunc("GET /api/s/{token}/file", s.handleShareFile)
	mux.HandleFunc("GET /api/s/{token}/thumb", s.handleShareThumb)
	mux.HandleFunc("GET /api/s/{token}/zip", s.handleShareZip)
	mux.HandleFunc("PUT /api/s/{token}/upload", s.handleShareUpload)
	mux.HandleFunc("POST /api/s/{token}/mkdir", s.handleShareMkdir)
	mux.HandleFunc("POST /api/s/{token}/delete", s.handleShareDelete)

	// Authenticated API
	a := func(h http.HandlerFunc) http.Handler { return s.requireUser(h) }
	mux.Handle("GET /api/me", a(s.handleMe))
	mux.Handle("POST /api/me/password", a(s.handleChangePassword))
	mux.Handle("PUT /api/me/prefs", a(s.handlePrefs))
	mux.Handle("DELETE /api/me/sessions/{id}", a(s.handleEndSession))
	mux.Handle("POST /api/me/sessions/end-others", a(s.handleEndOtherSessions))
	mux.Handle("GET /api/me/security", a(s.handleSecurity))
	mux.Handle("POST /api/me/2fa/setup", a(s.handle2FASetup))
	mux.Handle("POST /api/me/2fa/enable", a(s.handle2FAEnable))
	mux.Handle("POST /api/me/2fa/disable", a(s.handle2FADisable))
	mux.Handle("POST /api/me/2fa/recovery", a(s.handleRecoveryCodes))
	mux.Handle("POST /api/me/app-passwords", a(s.handleAppPasswordCreate))
	mux.Handle("DELETE /api/me/app-passwords/{id}", a(s.handleAppPasswordDelete))
	mux.Handle("GET /api/home", a(s.handleHome))
	mux.Handle("GET /api/activity", a(s.handleActivity))
	mux.Handle("GET /api/shares", a(s.handleSharesList))
	mux.Handle("POST /api/shares", a(s.handleShareCreate))
	mux.Handle("POST /api/shares/{id}", a(s.handleShareUpdate))
	mux.Handle("DELETE /api/shares/{id}", a(s.handleShareRemove))
	mux.Handle("GET /api/users/names", a(s.handleUserNames))
	mux.Handle("GET /api/me/passkeys", a(s.handlePasskeyList))
	mux.Handle("POST /api/me/passkeys/begin", a(s.handlePasskeyBegin))
	mux.Handle("POST /api/me/passkeys/finish", a(s.handlePasskeyFinish))
	mux.Handle("DELETE /api/me/passkeys/{id}", a(s.handlePasskeyDelete))
	mux.Handle("GET /api/me/alerts", a(s.handleAlertsGet))
	mux.Handle("PUT /api/me/alerts", a(s.handleAlertsSet))
	mux.Handle("POST /api/me/alerts/test", a(s.handleAlertsTest))
	mux.Handle("GET /api/me/guard", a(s.handleGuardGet))
	mux.Handle("PUT /api/me/guard", a(s.handleGuardSet))
	mux.Handle("POST /api/me/guard/release", a(s.handleGuardRelease))
	mux.Handle("POST /api/star", a(s.handleStar))
	mux.Handle("POST /api/folders/style", a(s.handleFolderStyle))
	mux.Handle("GET /api/me/retention", a(s.handleRetention))
	mux.Handle("PUT /api/me/retention", a(s.handleSetRetention))
	mux.Handle("GET /api/versions", a(s.handleVersions))
	mux.Handle("GET /api/versions/{id}/content", a(s.handleVersionContent))
	mux.Handle("POST /api/versions/{id}/restore", a(s.handleVersionRestore))
	mux.Handle("DELETE /api/versions/{id}", a(s.handleVersionDelete))
	mux.Handle("POST /api/versions/delete-all", a(s.handleVersionsDeleteAll))
	mux.Handle("GET /api/storage", a(s.handleStorage))
	mux.Handle("GET /api/storage/duplicates", a(s.handleDuplicates))
	mux.Handle("GET /api/trash", a(s.handleTrashList))
	mux.Handle("POST /api/trash/restore", a(s.handleTrashRestore))
	mux.Handle("POST /api/trash/delete", a(s.handleTrashDelete))
	mux.Handle("POST /api/trash/empty", a(s.handleTrashEmpty))
	mux.Handle("GET /api/files", a(s.handleList))
	mux.Handle("GET /api/files/content", a(s.handleDownload))
	mux.Handle("PUT /api/files/content", a(s.handlePut))
	mux.Handle("GET /api/files/zip", a(s.handleZip))
	mux.Handle("POST /api/files/hashes", a(s.handleHashes))
	mux.Handle("GET /api/files/tree", a(s.handleTree))
	mux.Handle("POST /api/files/mkdir", a(s.handleMkdir))
	mux.Handle("POST /api/files/move", a(s.handleMove))
	mux.Handle("POST /api/files/copy", a(s.handleCopy))
	mux.Handle("POST /api/files/delete", a(s.handleDelete))
	mux.Handle("POST /api/files/unzip", a(s.handleUnzip))
	mux.Handle("GET /api/thumb", a(s.handleThumb))
	mux.Handle("GET /api/size", a(s.handleSize))
	mux.Handle("POST /api/thumb", a(s.handlePoster))
	mux.Handle("GET /api/media", a(s.handleMedia))
	mux.Handle("GET /api/video", a(s.handleVideoInfo))
	mux.Handle("POST /api/video/play", a(s.handleVideoPlay))
	mux.Handle("GET /api/video/play", a(s.handleVideoPlayable))
	mux.Handle("POST /api/video/edit", a(s.handleVideoEdit))
	mux.Handle("GET /api/video/jobs/{id}", a(s.handleVideoJob))
	mux.Handle("DELETE /api/video/jobs/{id}", a(s.handleVideoStop))
	mux.Handle("GET /api/places", a(s.handlePlaces))
	mux.Handle("GET /api/albums", a(s.handleAlbums))
	mux.Handle("POST /api/albums", a(s.handleAlbumCreate))
	mux.Handle("GET /api/albums/{id}", a(s.handleAlbum))
	mux.Handle("POST /api/albums/{id}", a(s.handleAlbumUpdate))
	mux.Handle("DELETE /api/albums/{id}", a(s.handleAlbumDelete))
	mux.Handle("POST /api/albums/{id}/items", a(s.handleAlbumItems))
	mux.Handle("GET /api/tags", a(s.handleTags))
	mux.Handle("POST /api/tags", a(s.handleTagCreate))
	mux.Handle("POST /api/tags/of", a(s.handleTagsOf))
	mux.Handle("PUT /api/tags/{id}", a(s.handleTagUpdate))
	mux.Handle("DELETE /api/tags/{id}", a(s.handleTagDelete))
	mux.Handle("GET /api/tags/{id}/items", a(s.handleTagItems))
	mux.Handle("POST /api/tags/{id}/items", a(s.handleTagSet))
	mux.Handle("GET /api/autosort", a(s.handleSortGet))
	mux.Handle("PUT /api/autosort", a(s.handleSortSet))
	mux.Handle("POST /api/autosort/rules", a(s.handleRuleCreate))
	mux.Handle("PUT /api/autosort/rules/{id}", a(s.handleRuleUpdate))
	mux.Handle("DELETE /api/autosort/rules/{id}", a(s.handleRuleDelete))
	mux.Handle("POST /api/autosort/rules/{id}/run", a(s.handleRuleRun))
	mux.Handle("GET /api/search", a(s.handleSearch))
	mux.Handle("POST /api/uploads", a(s.handleUploadCreate))
	mux.Handle("GET /api/uploads/{id}", a(s.handleUploadStatus))
	mux.Handle("PUT /api/uploads/{id}", a(s.handleUploadChunk))
	mux.Handle("POST /api/uploads/{id}/finish", a(s.handleUploadFinish))
	mux.Handle("DELETE /api/uploads/{id}", a(s.handleUploadCancel))

	// Admin API
	ad := func(h http.HandlerFunc) http.Handler { return s.requireUser(s.requireAdmin(h)) }
	mux.Handle("GET /api/admin/users", ad(s.handleUsers))
	mux.Handle("POST /api/admin/users", ad(s.handleCreateUser))
	mux.Handle("POST /api/admin/users/{id}", ad(s.handleUpdateUser))
	mux.Handle("POST /api/admin/users/{id}/password", ad(s.handleResetPassword))
	mux.Handle("DELETE /api/admin/users/{id}", ad(s.handleDeleteUser))
	mux.Handle("POST /api/admin/users/{id}/2fa-off", ad(s.handleAdminReset2FA))
	mux.Handle("GET /api/admin/update", ad(s.handleUpdate))
	mux.Handle("POST /api/admin/update", ad(s.handleUpdateCheck))
	mux.Handle("GET /api/admin/health", ad(s.handleHealth))
	mux.Handle("GET /api/admin/backups", ad(s.handleBackups))
	mux.Handle("POST /api/admin/backups", ad(s.handleBackupNow))
	mux.Handle("GET /api/admin/backups/{name}/download", ad(s.handleBackupDownload))
	mux.Handle("POST /api/admin/backups/{name}/check", ad(s.handleBackupCheck))
	mux.Handle("GET /api/admin/offsite", ad(s.handleOffsiteGet))
	mux.Handle("PUT /api/admin/offsite", ad(s.handleOffsiteSet))
	mux.Handle("POST /api/admin/offsite/test", ad(s.handleOffsiteTest))
	mux.Handle("POST /api/admin/offsite/run", ad(s.handleOffsiteRun))
	mux.Handle("PUT /api/admin/branding", ad(s.handleBrandingName))
	mux.Handle("PUT /api/admin/branding/{which}", ad(s.handleBrandingSet))
	mux.Handle("DELETE /api/admin/branding/{which}", ad(s.handleBrandingSet))
	mux.Handle("GET /api/admin/remote-check", ad(s.handleRemoteCheck))
	mux.Handle("GET /api/admin/speedtest", ad(s.handleSpeedDown))
	mux.Handle("POST /api/admin/speedtest", ad(s.handleSpeedUp))

	// WebDAV (all methods)
	mux.Handle("/dav/", &dav.Handler{Store: s.Store, Files: s.Files, Trash: s.Trash, Styles: s.Styles, Versions: s.Versions, Limiter: s.Limiter, ClientIP: s.clientIP, Written: s.written, Activity: s.davAct, Guard: s.Guard, Moved: s.shareMoved})
	mux.Handle("/dav", http.RedirectHandler("/dav/", http.StatusMovedPermanently))
	// Windows' WebDAV client probes the server root with OPTIONS before it
	// talks to /dav/; answer like a DAV server so mapping a drive works.
	mux.HandleFunc("OPTIONS /{$}", dav.RootOptions)

	return newIdleTrim().wrap(s.securityHeaders(gzipJSON(s.csrf(mux))))
}

// page serves an HTML page; protected pages redirect to /login when logged out.
func (s *Server) page(assets *assetStore, name string, protected bool) http.HandlerFunc {
	page := assets.files[name]
	return func(w http.ResponseWriter, r *http.Request) {
		if protected {
			if _, err := s.sessionUser(r); err != nil {
				http.Redirect(w, r, "/login", http.StatusFound)
				return
			}
		}
		if page == nil {
			http.NotFound(w, r)
			return
		}
		page.serve(w, r, "no-cache")
	}
}

func (s *Server) securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/dav") {
			hd := w.Header()
			hd.Set("X-Content-Type-Options", "nosniff")
			hd.Set("Referrer-Policy", "same-origin")
			// File content may be framed by our own viewer (PDFs); everything else may not.
			// HTML and SVG are never served inline, so framing them is harmless.
			ancestors, xfo := "'none'", "DENY"
			if r.URL.Path == "/api/files/content" {
				ancestors, xfo = "'self'", "SAMEORIGIN"
			}
			hd.Set("X-Frame-Options", xfo)
			hd.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob: https://tile.openstreetmap.org; style-src 'self'; script-src 'self'; frame-ancestors "+ancestors)
		}
		h.ServeHTTP(w, r)
	})
}

// csrf: state-changing /api requests must carry the X-AV header (which a
// cross-site form cannot set) and, if present, a same-host Origin.
func (s *Server) csrf(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("X-AV") != "1" {
				jsonErr(w, http.StatusForbidden, "missing X-AV header")
				return
			}
			if o := r.Header.Get("Origin"); o != "" {
				i := strings.Index(o, "://")
				host := ""
				if i >= 0 {
					host = o[i+3:]
				}
				fwd := s.fromTrustedProxy(r) && host != "" && host == r.Header.Get("X-Forwarded-Host")
				if host != r.Host && !fwd {
					jsonErr(w, http.StatusForbidden, "cross-origin request refused")
					return
				}
			}
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) sessionUser(r *http.Request) (*auth.User, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil, err
	}
	return s.Store.SessionUser(c.Value, s.client(r))
}

func (s *Server) requireUser(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := s.sessionUser(r)
		if err != nil {
			jsonErr(w, http.StatusUnauthorized, "not logged in")
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	})
}

func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !userFrom(r).IsAdmin {
			jsonErr(w, http.StatusForbidden, "admin only")
			return
		}
		h(w, r)
	}
}

// clientIP is the visitor's address. Behind a trusted proxy (AV_TRUST_PROXY,
// and only when the proxy itself connects from a private address, so nobody
// on the internet can fake it) it comes from Cf-Connecting-Ip or the last
// X-Forwarded-For entry, which is the one the proxy added.
func (s *Server) client(r *http.Request) auth.Client {
	return auth.Client{IP: s.clientIP(r), UserAgent: r.UserAgent()}
}

func (s *Server) clientIP(r *http.Request) string {
	if s.fromTrustedProxy(r) {
		if ip := strings.TrimSpace(r.Header.Get("Cf-Connecting-Ip")); net.ParseIP(ip) != nil {
			return ip
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	return peerIP(r)
}

func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// fromTrustedProxy: forwarded headers are believed only with AV_TRUST_PROXY
// and only from a proxy on this machine or the local network (Docker,
// Tailscale, cloudflared, Caddy...).
func (s *Server) fromTrustedProxy(r *http.Request) bool {
	return s.Cfg.TrustProxy && isLocalIP(net.ParseIP(peerIP(r)))
}

// viaProxy: the request was forwarded by a trusted proxy.
func (s *Server) viaProxy(r *http.Request) bool {
	return s.fromTrustedProxy(r) && (r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Proto") != "" || r.Header.Get("Cf-Connecting-Ip") != "")
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// isLocalIP: loopback, private (RFC 1918 / ULA), link-local, or the
// 100.64.0.0/10 range Tailscale uses.
func isLocalIP(ip net.IP) bool {
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip))
}

func (s *Server) secure(r *http.Request) bool {
	return s.Cfg.SecureCookie || r.TLS != nil || (s.fromTrustedProxy(r) && r.Header.Get("X-Forwarded-Proto") == "https")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

// fileErr maps storage errors to HTTP responses.
func fileErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, files.ErrBadPath):
		jsonErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, files.ErrExists):
		jsonErr(w, http.StatusConflict, "a file or folder with that name already exists")
	case errors.Is(err, files.ErrQuota):
		jsonErr(w, http.StatusInsufficientStorage, "storage quota exceeded")
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, files.ErrUploadNotFound):
		jsonErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, files.ErrIncomplete), errors.Is(err, files.ErrBadChunk):
		jsonErr(w, http.StatusBadRequest, err.Error())
	default:
		log.Printf("storage error: %v", err)
		jsonErr(w, http.StatusInternalServerError, "storage error")
	}
}

// Serve runs HTTP (and HTTPS, unless it is off) until ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	var tlsCfg *tls.Config
	if s.Cfg.HTTPSAddr != "off" {
		certFile, keyFile, _, err := s.certFiles()
		if err == nil {
			tlsCfg, err = loadTLS(certFile, keyFile)
		}
		if err != nil {
			return err
		}
		s.certPath = certFile
	}
	handler := s.Handler()
	if s.Cfg.SFTPAddr != "" && s.Cfg.SFTPAddr != "off" {
		if ln, err := net.Listen("tcp", s.Cfg.SFTPAddr); err != nil {
			log.Printf("SFTP is off: %v", err) // the website works without it
		} else {
			s.sftpOn = true
			stopped := make(chan struct{})
			sctx, cancel := context.WithCancel(ctx)
			defer func() { cancel(); <-stopped }()
			go func() {
				defer close(stopped)
				log.Printf("AeroVault SFTP listening on %s", s.Cfg.SFTPAddr)
				if err := s.sftpServer().Serve(sctx, ln); err != nil {
					log.Printf("SFTP stopped: %v", err)
				}
			}()
		}
	}
	mk := func(addr string, h http.Handler) *http.Server {
		return &http.Server{
			Addr:              addr,
			Handler:           h,
			ReadHeaderTimeout: 15 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
			// Go's HTTP/2 default lets the browser have only 1 MB in flight per
			// connection, which caps uploads at 1 MB per round trip (about
			// 20 MB/s at 50 ms away from home). The buffers fill only while
			// the disk is slower than the network.
			HTTP2: &http.HTTP2Config{MaxReceiveBufferPerConnection: 8 << 20, MaxReceiveBufferPerStream: 4 << 20},
		}
	}
	httpHandler := handler
	if tlsCfg != nil && s.Cfg.HTTPSRedirect {
		httpHandler = s.redirectHTTPS(handler)
	}
	servers := []*http.Server{mk(s.Cfg.Addr, httpHandler)}
	errc := make(chan error, 2)
	go func() {
		log.Printf("AeroVault HTTP listening on %s", s.Cfg.Addr)
		errc <- servers[0].ListenAndServe()
	}()
	if tlsCfg != nil {
		hs := mk(s.Cfg.HTTPSAddr, handler)
		hs.TLSConfig = tlsCfg
		servers = append(servers, hs)
		ln, err := net.Listen("tcp", s.Cfg.HTTPSAddr)
		if err != nil {
			return err
		}
		go func() {
			log.Printf("AeroVault HTTPS listening on %s (http:// there is redirected to https://)", s.Cfg.HTTPSAddr)
			errc <- hs.ServeTLS(newSniffListener(ln), "", "")
		}()
	}
	select {
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, srv := range servers {
		srv.Shutdown(c)
	}
	return nil
}
