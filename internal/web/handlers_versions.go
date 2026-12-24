package web

import (
	"errors"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/reapertakumi/aerovault/internal/files"
)

// ---- retention settings (versions & trash) ----

func (s *Server) handleRetention(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Versions.Retention(userFrom(r).ID))
}

func (s *Server) handleSetRetention(w http.ResponseWriter, r *http.Request) {
	var req files.Retention
	if !readJSON(w, r, &req) {
		return
	}
	if !req.Valid() {
		jsonErr(w, http.StatusBadRequest, "invalid settings")
		return
	}
	if err := s.Versions.SetRetention(userFrom(r).ID, req); err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	s.Trash.Purge(time.Now())
	writeJSON(w, http.StatusOK, req)
}

// ---- versions ----

func (s *Server) handleVersions(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	list, err := s.Versions.List(u.ID, r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list, "retention": s.Versions.Retention(u.ID)})
}

func versionErr(w http.ResponseWriter, err error) {
	if errors.Is(err, files.ErrVersionNotFound) {
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	}
	fileErr(w, err)
}

func (s *Server) handleVersionContent(w http.ResponseWriter, r *http.Request) {
	ver, abs, err := s.Versions.Get(userFrom(r).ID, r.PathValue("id"))
	if err != nil {
		versionErr(w, err)
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		fileErr(w, err)
		return
	}
	defer f.Close()
	name := files.VersionName(ver)
	kind := "inline"
	if r.URL.Query().Get("download") == "1" {
		kind = "attachment"
	}
	ctype := mime.TypeByExtension(filepath.Ext(name))
	ext := path.Ext(name)
	if ctype == "" || (kind == "inline" && (ctype == "image/svg+xml" || ext == ".html" || ext == ".htm")) {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", contentDisposition(kind, name))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, name, time.Unix(ver.ModTime, 0), f)
}

func (s *Server) handleVersionRestore(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	p, err := s.Versions.Restore(userFrom(r).ID, root, r.PathValue("id"))
	if err != nil {
		versionErr(w, err)
		return
	}
	s.arrived(userFrom(r).ID, root, p) // new thumbnail and search text
	s.act(r, "version-restore", p, "", 0)
	writeJSON(w, http.StatusOK, map[string]string{"path": p})
}

func (s *Server) handleVersionDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.Versions.Delete(userFrom(r).ID, r.PathValue("id")); err != nil {
		versionErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleVersionsDeleteAll(w http.ResponseWriter, r *http.Request) {
	n, err := s.Versions.DeleteAll(userFrom(r).ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": n})
}

// ---- storage ----

func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	u := userFrom(r)
	b, err := s.Files.Breakdown(r.Context(), root)
	if err != nil {
		fileErr(w, err)
		return
	}
	stars, _ := s.Styles.Starred(u.ID)
	for i := range b.Largest {
		b.Largest[i].Starred = stars[b.Largest[i].Path].Starred
	}
	vc, vb := s.Versions.Stats(u.ID)
	trash, _ := s.Trash.List(u.ID)
	out := map[string]any{
		"breakdown":     b,
		"trashBytes":    s.Trash.Bytes(u.ID),
		"trashItems":    len(trash),
		"versionBytes":  vb,
		"versionCount":  vc,
		"quotaBytes":    u.QuotaBytes,
		"usedBytes":     b.Bytes + s.Trash.Bytes(u.ID) + vb,
		"retention":     s.Versions.Retention(u.ID),
		"uploadPending": s.Uploads.PendingBytes(u.ID),
	}
	if s.Health != nil {
		for _, d := range s.Health.Disks() {
			if d.Name == "Files" {
				out["diskFree"], out["diskTotal"] = d.Free, d.Total
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDuplicates(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	start := time.Now()
	groups, wasted, err := s.Dups.Find(r.Context(), root)
	if err != nil {
		fileErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups, "wasted": wasted, "seconds": time.Since(start).Seconds()})
}

// ---- admin: server health ----

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	rep := s.Health.Report()
	type warn struct {
		Level string `json:"level"` // warn | bad
		Text  string `json:"text"`
	}
	warns := []warn{}
	for _, d := range rep.Disks {
		if d.Total > 0 && d.Same == "" {
			used := 1 - float64(d.Free)/float64(d.Total)
			switch {
			case used > 0.95:
				warns = append(warns, warn{"bad", d.Name + " disk is almost full"})
			case used > 0.85:
				warns = append(warns, warn{"warn", d.Name + " disk is over 85% full"})
			}
		}
	}
	switch t := rep.CPU.TempC; {
	case t >= 80:
		warns = append(warns, warn{"bad", "CPU is very hot; the Pi slows itself down above 80 °C"})
	case t >= 70:
		warns = append(warns, warn{"warn", "CPU is warm; check the fan or case airflow"})
	}
	for _, n := range rep.Throttle.Now {
		warns = append(warns, warn{"bad", n + " right now"})
	}
	for _, p := range rep.Throttle.Past {
		if p == "Under-voltage" {
			warns = append(warns, warn{"warn", "Under-voltage happened since boot: use the official 27 W (5 V 5 A) power supply"})
		}
	}
	if m := rep.Memory; m.Limit > 0 && m.Used > m.Limit*9/10 {
		warns = append(warns, warn{"warn", "AeroVault is close to its memory limit"})
	}
	snaps, _ := s.Backups.List()
	var last any
	if len(snaps) > 0 {
		last = snaps[0]
		switch {
		case snaps[0].Status == "failed":
			warns = append(warns, warn{"bad", "The last backup failed: " + snaps[0].Error})
		case s.Cfg.BackupTime != "off" && snaps[0].Status == "ok" && time.Since(time.Unix(snaps[0].StartedAt, 0)) > 50*time.Hour:
			warns = append(warns, warn{"warn", "No backup in the last two days"})
		}
	} else if s.Cfg.BackupTime != "off" {
		warns = append(warns, warn{"warn", "No backup has run yet"})
	}
	// The newest snapshot that was checked must have passed.
	for _, sn := range snaps {
		if sn.OnDisk && sn.Check != nil {
			if !sn.Check.OK {
				why := sn.Check.DB
				if why == "ok" && len(sn.Check.Problems) > 0 {
					why = sn.Check.Problems[0]
				}
				warns = append(warns, warn{"bad", "Backup " + sn.Name + " failed its restore check: " + why})
			}
			break
		}
	}
	users, _ := s.Store.ListUsers()
	var used int64
	for _, u := range users {
		n, _ := s.Files.Usage(u.ID)
		used += n
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"report": rep, "warnings": warns, "lastBackup": last, "backupRunning": s.Backups.Running(),
		"backupSchedule": s.Cfg.BackupTime, "users": len(users), "usedBytes": used, "version": s.Version,
	})
}
