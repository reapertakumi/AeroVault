// Package update asks GitHub whether a newer AeroVault image has been built
// than the one running. Images are built from every commit to main (and
// from v* tags), and the build stamps "<branch or tag>-<commit>" into the
// binary, so comparing that commit with the branch head says how far behind
// this server is, and what changed.
//
// Only the public GitHub API is contacted, without any data about this
// server. AV_UPDATE_CHECK=false turns it off.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	every      = 12 * time.Hour
	firstAfter = 2 * time.Minute
	maxShown   = 30
)

type Commit struct {
	SHA     string `json:"sha"`
	Message string `json:"message"`
	Date    int64  `json:"date"`
}

type Info struct {
	Enabled   bool     `json:"enabled"`
	Current   string   `json:"current"`           // e.g. main-1a2b3c4
	Track     string   `json:"track,omitempty"`   // branch, or "releases" for tag builds
	Latest    string   `json:"latest,omitempty"`  // newest commit or tag on the track
	Behind    int      `json:"behind"`            // commits this server is behind
	Commits   []Commit `json:"commits,omitempty"` // newest first
	CheckedAt int64    `json:"checkedAt,omitempty"`
	Error     string   `json:"error,omitempty"`
	URL       string   `json:"url,omitempty"` // where to read the changes
}

// Available reports whether a newer image is out.
func (i Info) Available() bool { return i.Behind > 0 }

type Checker struct {
	Repo    string // owner/name
	Version string // as stamped at build time
	API     string // https://api.github.com, or a test server
	HTTP    *http.Client

	mu   sync.Mutex
	info Info
	busy bool
}

func New(repo, version string, enabled bool) *Checker {
	c := &Checker{Repo: repo, Version: version, API: "https://api.github.com", HTTP: &http.Client{Timeout: 20 * time.Second}}
	c.info = Info{Enabled: enabled, Current: short(version)}
	if enabled {
		if _, _, err := parse(version); err != nil {
			c.info.Enabled = false
			c.info.Error = err.Error()
		}
	}
	return c
}

var stampRe = regexp.MustCompile(`^(.+)-([0-9a-f]{40})$`)

// parse splits "main-<sha>" into track and commit.
func parse(v string) (track, sha string, err error) {
	m := stampRe.FindStringSubmatch(v)
	if m == nil {
		return "", "", errors.New("this is a local build (version " + v + "), so there is nothing to compare")
	}
	return m[1], m[2], nil
}

// short turns main-<40 hex> into main-<7 hex>.
func short(v string) string {
	if m := stampRe.FindStringSubmatch(v); m != nil {
		return m[1] + "-" + m[2][:7]
	}
	return v
}

func isTag(track string) bool {
	return len(track) > 1 && track[0] == 'v' && track[1] >= '0' && track[1] <= '9'
}

// Info returns the result of the last check.
func (c *Checker) Info() Info {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.info
}

// Run checks shortly after start, then twice a day, until ctx ends.
func (c *Checker) Run(ctx context.Context) {
	if !c.Info().Enabled {
		return
	}
	t := time.NewTimer(firstAfter)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if i := c.Check(ctx); i.Available() {
			log.Printf("update: a newer AeroVault is out (%d changes); docker compose pull && docker compose up -d", i.Behind)
		}
		t.Reset(every)
	}
}

// Check asks GitHub now.
func (c *Checker) Check(ctx context.Context) Info {
	c.mu.Lock()
	if !c.info.Enabled || c.busy {
		i := c.info
		c.mu.Unlock()
		return i
	}
	c.busy = true
	c.mu.Unlock()

	i, err := c.check(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.busy = false
	if err != nil {
		c.info.Error = err.Error()
		c.info.CheckedAt = time.Now().Unix()
		return c.info
	}
	c.info = i
	return i
}

func (c *Checker) check(ctx context.Context) (Info, error) {
	track, sha, err := parse(c.Version)
	if err != nil {
		return Info{}, err
	}
	i := Info{Enabled: true, Current: short(c.Version), Track: track, CheckedAt: time.Now().Unix()}
	head := track
	if isTag(track) {
		var rel struct {
			Tag string `json:"tag_name"`
		}
		if err := c.get(ctx, "/repos/"+c.Repo+"/releases/latest", &rel); err != nil {
			return i, err
		}
		i.Track, head = "releases", rel.Tag
	}
	var cmp struct {
		Status  string `json:"status"`
		AheadBy int    `json:"ahead_by"`
		HTMLURL string `json:"html_url"`
		Commits []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
				Author  struct {
					Date time.Time `json:"date"`
				} `json:"author"`
			} `json:"commit"`
		} `json:"commits"`
	}
	if err := c.get(ctx, "/repos/"+c.Repo+"/compare/"+sha+"..."+head, &cmp); err != nil {
		return i, err
	}
	switch n := len(cmp.Commits); {
	case isTag(head):
		i.Latest = head
	case n > 0:
		i.Latest = cmp.Commits[n-1].SHA[:7]
	default:
		i.Latest = sha[:7]
	}
	if cmp.Status != "ahead" && cmp.Status != "diverged" {
		return i, nil // identical, or this build is newer than the branch
	}
	i.Behind, i.URL = cmp.AheadBy, cmp.HTMLURL
	for k := len(cmp.Commits) - 1; k >= 0 && len(i.Commits) < maxShown; k-- {
		m := cmp.Commits[k]
		msg, _, _ := strings.Cut(m.Commit.Message, "\n")
		i.Commits = append(i.Commits, Commit{SHA: m.SHA[:7], Message: msg, Date: m.Commit.Author.Date.Unix()})
	}
	return i, nil
}

func (c *Checker) get(ctx context.Context, p string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.API+p, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AeroVault-update-check")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return errors.New("could not reach GitHub: " + err.Error())
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("GitHub does not know this build (%s); it may come from a fork or a private repository", short(c.Version))
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return errors.New("GitHub is rate limiting this address; it will try again later")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("GitHub answered %s", resp.Status)
	}
	return json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(v)
}
