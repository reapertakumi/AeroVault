// Package alerts sends push notifications to a user's phone through ntfy
// (https://ntfy.sh or a self-hosted ntfy server): new sign-ins, failed
// sign-ins, the ransomware guard stepping in, and share activity.
package alerts

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Events a user can turn on or off.
var Events = []string{"login", "fail", "guard", "share"}

type Settings struct {
	URL    string   `json:"url"`
	Events []string `json:"events"`
}

type Alerts struct {
	db     *sql.DB
	client *http.Client

	mu   sync.Mutex
	last map[string]time.Time // throttle, by user + event + key
}

func New(db *sql.DB) *Alerts {
	return &Alerts{db: db, last: map[string]time.Time{},
		client: &http.Client{Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// ValidURL accepts an http(s) ntfy topic URL like https://ntfy.sh/my-topic.
func ValidURL(u string) error {
	if u == "" {
		return nil
	}
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "https" && p.Scheme != "http") || p.Host == "" || len(p.Path) < 2 || len(u) > 500 {
		return errors.New("use a topic address like https://ntfy.sh/your-secret-topic")
	}
	return nil
}

func (a *Alerts) Get(userID int64) Settings {
	st := Settings{Events: Events}
	var ev string
	if a.db.QueryRow(`SELECT url, events FROM alerts WHERE user_id=?`, userID).Scan(&st.URL, &ev) == nil {
		st.Events = []string{}
		for _, e := range strings.Split(ev, ",") {
			if e != "" {
				st.Events = append(st.Events, e)
			}
		}
	}
	return st
}

func (a *Alerts) Set(userID int64, st Settings) error {
	if err := ValidURL(st.URL); err != nil {
		return err
	}
	keep := []string{}
	for _, e := range st.Events {
		for _, k := range Events {
			if e == k {
				keep = append(keep, e)
			}
		}
	}
	_, err := a.db.Exec(`INSERT INTO alerts(user_id, url, events) VALUES(?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET url=excluded.url, events=excluded.events`, userID, st.URL, strings.Join(keep, ","))
	return err
}

// Send pushes an alert if the user turned on that event. Calls with the same
// throttle key within the window are dropped, so a stream of failed sign-ins
// makes one alert, not hundreds.
func (a *Alerts) Send(userID int64, event, title, msg, throttleKey string, window time.Duration) {
	st := a.Get(userID)
	if st.URL == "" {
		return
	}
	on := false
	for _, e := range st.Events {
		on = on || e == event
	}
	if !on {
		return
	}
	if window > 0 {
		k := strconv.FormatInt(userID, 10) + "|" + event + "|" + throttleKey
		a.mu.Lock()
		if t, ok := a.last[k]; ok && time.Since(t) < window {
			a.mu.Unlock()
			return
		}
		if len(a.last) > 5000 {
			a.last = map[string]time.Time{}
		}
		a.last[k] = time.Now()
		a.mu.Unlock()
	}
	go a.push(st.URL, event, title, msg)
}

// Test sends a test alert right away and reports what went wrong.
func (a *Alerts) Test(u string) error {
	if err := ValidURL(u); err != nil || u == "" {
		return errors.New("set an address first")
	}
	return a.push(u, "test", "AeroVault", "Alerts work. You will get a message here when something needs your attention.")
}

func (a *Alerts) push(u, event, title, msg string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(msg))
	if err != nil {
		return err
	}
	req.Header.Set("Title", strings.NewReplacer("\r", " ", "\n", " ").Replace(title))
	tags := map[string]string{"login": "key", "fail": "warning", "guard": "rotating_light", "share": "link", "test": "white_check_mark"}[event]
	req.Header.Set("Tags", tags)
	if event == "guard" || event == "fail" {
		req.Header.Set("Priority", "high")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		log.Printf("alerts: %v", err)
		return errors.New("could not reach the alert server")
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		log.Printf("alerts: %s answered %s", req.URL.Host, resp.Status)
		return errors.New("the alert server answered " + resp.Status)
	}
	return nil
}
