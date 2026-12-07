// Package dav serves each user's files over WebDAV at /dav/.
package dav

import (
	"log"
	"net/http"
	"sync"

	"golang.org/x/net/webdav"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/files"
)

const Prefix = "/dav"

type Handler struct {
	Store    *auth.Store
	Files    *files.Service
	Limiter  *auth.Limiter
	ClientIP func(*http.Request) string

	mu    sync.Mutex
	locks map[int64]webdav.LockSystem
}

func (h *Handler) lockSystem(userID int64) webdav.LockSystem {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.locks == nil {
		h.locks = map[int64]webdav.LockSystem{}
	}
	ls, ok := h.locks[userID]
	if !ok {
		ls = webdav.NewMemLS()
		h.locks[userID] = ls
	}
	return ls
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ip := h.ClientIP(r)
	if ok, _ := h.Limiter.Allowed(ip); !ok {
		http.Error(w, "too many failed logins, try later", http.StatusTooManyRequests)
		return
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		unauthorized(w)
		return
	}
	u, err := h.Store.AuthenticateBasic(user, pass)
	if err != nil {
		h.Limiter.Fail(ip)
		unauthorized(w)
		return
	}
	h.Limiter.Success(ip)

	root, err := h.Files.UserRoot(u.ID)
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodPut && u.QuotaBytes > 0 {
		if err := h.Files.CheckQuota(u.ID, u.QuotaBytes, max(r.ContentLength, 0)); err != nil {
			http.Error(w, "quota exceeded", http.StatusInsufficientStorage)
			return
		}
	}
	switch r.Method {
	case http.MethodPut, http.MethodDelete, "MOVE", "COPY":
		defer h.Files.InvalidateUsage(u.ID)
	}
	(&webdav.Handler{
		Prefix:     Prefix,
		FileSystem: webdav.Dir(root),
		LockSystem: h.lockSystem(u.ID),
		Logger: func(r *http.Request, err error) {
			if err != nil && r.Method != "PROPFIND" {
				log.Printf("webdav %s %s: %v", r.Method, r.URL.Path, err)
			}
		},
	}).ServeHTTP(w, r)
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="AeroVault", charset="UTF-8"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// RootOptions answers OPTIONS on paths outside /dav/ (Windows probes "/").
func RootOptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("DAV", "1, 2")
	w.Header().Set("MS-Author-Via", "DAV")
	w.Header().Set("Allow", "OPTIONS, GET, HEAD, PROPFIND")
	w.WriteHeader(http.StatusOK)
}
