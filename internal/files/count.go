package files

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

// countBudget is how long one listing may spend counting what is inside its
// folders. On a slow disk the rest simply shows no number.
const countBudget = 150 * time.Millisecond

type dirCount struct {
	mtime int64
	n     int
}

// counter remembers how many items a folder holds. A folder's time changes
// whenever something is added to or removed from it, so a count stays right
// until then.
type counter struct {
	mu sync.Mutex
	m  map[string]dirCount
}

func (c *counter) count(abs string, fi os.FileInfo) (int, bool) {
	mt := fi.ModTime().UnixNano()
	c.mu.Lock()
	d, ok := c.m[abs]
	c.mu.Unlock()
	if ok && d.mtime == mt {
		return d.n, true
	}
	f, err := os.Open(abs)
	if err != nil {
		return 0, false
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return 0, false
	}
	c.mu.Lock()
	if c.m == nil || len(c.m) > 20000 {
		c.m = map[string]dirCount{}
	}
	c.m[abs] = dirCount{mt, len(names)}
	c.mu.Unlock()
	return len(names), true
}

// CountItems returns how many files and folders are directly in a folder, or
// nil if it can't be read.
func (s *Service) CountItems(abs string, fi os.FileInfo) *int {
	if n, ok := s.counts.count(filepath.Clean(abs), fi); ok {
		return &n
	}
	return nil
}
