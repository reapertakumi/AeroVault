package web

import (
	"errors"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/autosort"
	"github.com/reapertakumi/aerovault/internal/files"
)

// sorter applies auto-sort rules to files a short while after they are
// written, so an app still busy with the file (WebDAV clients set dates and
// properties after the upload) is not disturbed.
type sorter struct {
	s      *Server
	delay  time.Duration
	mu     sync.Mutex
	timers map[string]*time.Timer
}

func newSorter(s *Server) *sorter {
	return &sorter{s: s, delay: 15 * time.Second, timers: map[string]*time.Timer{}}
}

// Written is told about every file a user wrote.
func (so *sorter) Written(userID int64, rel string) {
	rules := so.s.Rules
	if !rules.Enabled(userID) || len(rules.For(userID, path.Dir(rel))) == 0 {
		return
	}
	key := strconv.FormatInt(userID, 10) + "\x00" + rel
	so.mu.Lock()
	defer so.mu.Unlock()
	if t := so.timers[key]; t != nil {
		t.Stop()
	}
	so.timers[key] = time.AfterFunc(so.delay, func() {
		so.mu.Lock()
		delete(so.timers, key)
		so.mu.Unlock()
		if !rules.Enabled(userID) {
			return
		}
		for _, r := range rules.For(userID, path.Dir(rel)) {
			if r.Matches(path.Base(rel)) {
				so.s.sortOne(userID, r, rel)
				return
			}
		}
	})
}

// sortOne moves one file as the rule says; it returns the new path, or ""
// when the file was left alone.
func (s *Server) sortOne(userID int64, r autosort.Rule, rel string) string {
	root, err := s.Files.UserRoot(userID)
	if err != nil {
		return ""
	}
	abs, err := files.Resolve(root, rel)
	if err != nil {
		return ""
	}
	fi, err := os.Lstat(abs)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	dir, err := files.CleanRel(autosort.Expand(r.Dest, fi.ModTime()))
	if err != nil || dir == path.Dir(rel) {
		return ""
	}
	absDir, err := files.Resolve(root, dir)
	if err != nil || os.MkdirAll(absDir, 0o750) != nil {
		return ""
	}
	to := path.Join(dir, freeName(absDir, path.Base(rel)))
	if s.Files.Move(root, rel, to) != nil {
		return ""
	}
	s.moveStyles(userID, rel, to)
	s.Rules.Moved(r.ID)
	if s.Activity != nil {
		s.Activity.Add(activity.Entry{UserID: userID, Action: "move", Path: rel, To: to, Size: fi.Size(), Device: activity.AutoSort})
	}
	return to
}

func (s *Server) handleSortGet(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	list, err := s.Rules.List(u.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": s.Rules.Enabled(u.ID), "rules": list})
}

func (s *Server) handleSortSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Rules.SetEnabled(userFrom(r).ID, req.Enabled); err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": req.Enabled})
}

// ruleFrom reads and checks a rule from the request.
func ruleFrom(w http.ResponseWriter, r *http.Request) (autosort.Rule, bool) {
	var rule autosort.Rule
	if !readJSON(w, r, &rule) {
		return rule, false
	}
	var err1, err2 error
	rule.Folder, err1 = files.CleanRel(rule.Folder)
	rule.Dest, err2 = files.CleanRel(strings.TrimSpace(rule.Dest))
	if err1 != nil || err2 != nil || rule.Dest == "/" && rule.Folder == "/" {
		jsonErr(w, http.StatusBadRequest, "choose both folders")
		return rule, false
	}
	if err := rule.Check(); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return rule, false
	}
	return rule, true
}

func (s *Server) handleRuleCreate(w http.ResponseWriter, r *http.Request) {
	rule, ok := ruleFrom(w, r)
	if !ok {
		return
	}
	u := userFrom(r)
	if s.Rules.Count(u.ID) >= 100 {
		jsonErr(w, http.StatusBadRequest, "you have 100 rules already")
		return
	}
	out, err := s.Rules.Create(u.ID, rule)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleRuleUpdate(w http.ResponseWriter, r *http.Request) {
	rule, ok := ruleFrom(w, r)
	if !ok {
		return
	}
	rule.ID = idOf(r)
	if err := s.Rules.Update(userFrom(r).ID, rule); err != nil {
		ruleErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func ruleErr(w http.ResponseWriter, err error) {
	if errors.Is(err, autosort.ErrNotFound) {
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	}
	jsonErr(w, http.StatusBadRequest, err.Error())
}

func (s *Server) handleRuleDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.Rules.Delete(userFrom(r).ID, idOf(r)); err != nil {
		ruleErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleRuleRun: POST /api/autosort/rules/{id}/run sorts the files already
// in the rule's folder now (also while auto-sort is off).
func (s *Server) handleRuleRun(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	u := userFrom(r)
	rule, err := s.Rules.Get(u.ID, idOf(r))
	if err != nil {
		ruleErr(w, err)
		return
	}
	list, err := s.Files.List(root, rule.Folder)
	if err != nil {
		fileErr(w, err)
		return
	}
	moved := 0
	for _, e := range list {
		if !e.IsDir && rule.Matches(e.Name) {
			if s.sortOne(u.ID, rule, path.Join(rule.Folder, e.Name)) != "" {
				moved++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"moved": moved})
}
