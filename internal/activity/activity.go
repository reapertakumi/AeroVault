// Package activity keeps a log of what happened to each user's files: who
// uploaded, changed, moved, deleted or shared what, from which device.
package activity

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"time"
)

// Entry is one thing that happened.
type Entry struct {
	ID       int64  `json:"id"`
	UserID   int64  `json:"-"`
	Username string `json:"user,omitempty"`
	At       int64  `json:"at"` // unix seconds
	Action   string `json:"action"`
	Path     string `json:"path"`
	To       string `json:"to,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Device   string `json:"device"`
	IP       string `json:"ip,omitempty"`
}

// Log writes entries in the background, a batch at a time, so recording
// an upload of thousands of files costs the uploads nothing.
type Log struct {
	db *sql.DB
	ch chan Entry
}

const (
	keepDays    = 365
	keepPerUser = 100000
)

func New(db *sql.DB) *Log { return &Log{db: db, ch: make(chan Entry, 20000)} }

// Add records an entry. It never blocks: if the log falls far behind, the
// entry is dropped.
func (l *Log) Add(e Entry) {
	if l == nil {
		return
	}
	if e.At == 0 {
		e.At = time.Now().Unix()
	}
	select {
	case l.ch <- e:
	default:
	}
}

// Run writes entries until ctx ends, and trims old ones once a day.
func (l *Log) Run(ctx context.Context) {
	prune := time.NewTicker(24 * time.Hour)
	defer prune.Stop()
	l.prune()
	for {
		select {
		case <-ctx.Done():
			l.flush(l.drain(nil))
			return
		case <-prune.C:
			l.prune()
		case e := <-l.ch:
			batch := l.drain([]Entry{e})
			l.flush(batch)
		}
	}
}

func (l *Log) drain(batch []Entry) []Entry {
	for len(batch) < 2000 {
		select {
		case e := <-l.ch:
			batch = append(batch, e)
		default:
			return batch
		}
	}
	return batch
}

// Flush writes what is waiting (tests, shutdown).
func (l *Log) Flush() { l.flush(l.drain(nil)) }

func (l *Log) flush(batch []Entry) {
	if len(batch) == 0 {
		return
	}
	tx, err := l.db.Begin()
	if err != nil {
		log.Printf("activity: %v", err)
		return
	}
	st, err := tx.Prepare(`INSERT INTO activity(user_id, at, action, path, to_path, size, device, ip) VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		tx.Rollback()
		log.Printf("activity: %v", err)
		return
	}
	for _, e := range batch {
		st.Exec(e.UserID, e.At, e.Action, e.Path, e.To, e.Size, e.Device, e.IP)
	}
	st.Close()
	if err := tx.Commit(); err != nil {
		log.Printf("activity: %v", err)
	}
}

func (l *Log) prune() {
	l.db.Exec(`DELETE FROM activity WHERE at < ?`, time.Now().AddDate(0, 0, -keepDays).Unix())
	l.db.Exec(`DELETE FROM activity WHERE id IN (
		SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY id DESC) AS n FROM activity) WHERE n > ?)`, keepPerUser)
}

// SortedTo tells where auto-sort moved the file that was at path, or "".
func (l *Log) SortedTo(userID int64, path string) string {
	if l == nil {
		return ""
	}
	var to string
	l.db.QueryRow(`SELECT to_path FROM activity WHERE user_id=? AND action='move' AND device=? AND path=? AND at>? ORDER BY id DESC LIMIT 1`,
		userID, AutoSort, path, time.Now().AddDate(0, 0, -7).Unix()).Scan(&to)
	return to
}

// AutoSort is the device name of moves made by the auto-sort rules.
const AutoSort = "Auto-sort"

// Query selects entries, newest first.
type Query struct {
	UserID int64  // 0: everyone (admins)
	Before int64  // entries with a smaller id (paging)
	Limit  int    // at most 500
	Text   string // part of a path or device
	Action string // one action, or "" for all
}

func (l *Log) List(q Query) ([]Entry, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 200
	}
	where := []string{"1=1"}
	args := []any{}
	if q.UserID > 0 {
		where = append(where, "a.user_id = ?")
		args = append(args, q.UserID)
	}
	if q.Before > 0 {
		where = append(where, "a.id < ?")
		args = append(args, q.Before)
	}
	if q.Action != "" {
		where = append(where, "a.action = ?")
		args = append(args, q.Action)
	}
	if t := strings.TrimSpace(q.Text); t != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(t) + "%"
		where = append(where, `(a.path LIKE ? ESCAPE '\' OR a.to_path LIKE ? ESCAPE '\' OR a.device LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	args = append(args, q.Limit)
	rows, err := l.db.Query(`SELECT a.id, a.user_id, COALESCE(u.username, ''), a.at, a.action, a.path, a.to_path, a.size, a.device, a.ip
		FROM activity a LEFT JOIN users u ON u.id = a.user_id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY a.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.UserID, &e.Username, &e.At, &e.Action, &e.Path, &e.To, &e.Size, &e.Device, &e.IP); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
