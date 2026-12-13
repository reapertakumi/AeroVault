// Package guard is the ransomware guard: when one WebDAV client deletes or
// overwrites a great many existing files in a short time (what ransomware
// does to a mapped drive), that client is stopped from changing anything
// until the user lets it go again in Settings. Old content is kept as
// versions and in the trash, so nothing is lost before it trips.
package guard

import (
	"database/sql"
	"strconv"
	"sync"
	"time"
)

const (
	Window    = 10 * time.Minute
	Threshold = 300 // destructive changes in Window before a client is stopped
)

type Block struct {
	Client string    `json:"client"` // device name
	IP     string    `json:"ip"`
	At     time.Time `json:"at"`
	key    string
}

type Guard struct {
	db *sql.DB

	mu     sync.Mutex
	hits   map[string][]time.Time // by user|ip|agent
	blocks map[int64][]Block
	off    map[int64]bool
	// Tripped is told when a client is stopped.
	Tripped func(userID int64, b Block)
}

func New(db *sql.DB) *Guard {
	return &Guard{db: db, hits: map[string][]time.Time{}, blocks: map[int64][]Block{}, off: map[int64]bool{}}
}

func key(userID int64, ip, agent string) string {
	return strconv.FormatInt(userID, 10) + "|" + ip + "|" + agent
}

// Enabled reports whether the user keeps the guard on (the default).
func (g *Guard) Enabled(userID int64) bool {
	g.mu.Lock()
	off, ok := g.off[userID]
	g.mu.Unlock()
	if ok {
		return !off
	}
	var v int = 1
	g.db.QueryRow(`SELECT guard FROM alerts WHERE user_id=?`, userID).Scan(&v)
	g.mu.Lock()
	g.off[userID] = v == 0
	g.mu.Unlock()
	return v != 0
}

func (g *Guard) SetEnabled(userID int64, on bool) error {
	_, err := g.db.Exec(`INSERT INTO alerts(user_id, guard) VALUES(?,?) ON CONFLICT(user_id) DO UPDATE SET guard=excluded.guard`, userID, on)
	g.mu.Lock()
	delete(g.off, userID)
	if !on {
		delete(g.blocks, userID)
	}
	g.mu.Unlock()
	return err
}

// Blocked reports whether this client was stopped.
func (g *Guard) Blocked(userID int64, ip, agent string) bool {
	k := key(userID, ip, agent)
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, b := range g.blocks[userID] {
		if b.key == k {
			return true
		}
	}
	return false
}

// Note records one destructive change (a delete, an overwrite of an
// existing file, or a rename that changes a file's type) by a client.
func (g *Guard) Note(userID int64, ip, agent, device string) {
	if !g.Enabled(userID) {
		return
	}
	k := key(userID, ip, agent)
	now := time.Now()
	g.mu.Lock()
	h := g.hits[k]
	cut := 0
	for cut < len(h) && now.Sub(h[cut]) > Window {
		cut++
	}
	h = append(h[cut:], now)
	g.hits[k] = h
	if len(g.hits) > 10000 {
		for kk, hh := range g.hits {
			if len(hh) == 0 || now.Sub(hh[len(hh)-1]) > Window {
				delete(g.hits, kk)
			}
		}
	}
	var tripped *Block
	if len(h) >= Threshold {
		for _, b := range g.blocks[userID] {
			if b.key == k {
				g.mu.Unlock()
				return
			}
		}
		b := Block{Client: device, IP: ip, At: now, key: k}
		g.blocks[userID] = append(g.blocks[userID], b)
		delete(g.hits, k)
		tripped = &b
	}
	g.mu.Unlock()
	if tripped != nil && g.Tripped != nil {
		g.Tripped(userID, *tripped)
	}
}

// Blocks lists the user's stopped clients.
func (g *Guard) Blocks(userID int64) []Block {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]Block{}, g.blocks[userID]...)
}

// Release lets all the user's stopped clients change files again.
func (g *Guard) Release(userID int64) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := len(g.blocks[userID])
	delete(g.blocks, userID)
	return n
}
