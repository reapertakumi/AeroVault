package files

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Chunked, resumable uploads. The client creates an upload with the final
// size, PUTs chunks at arbitrary offsets (in parallel if it likes), then
// finishes. Each chunk is written straight to disk with WriteAt.

var (
	ErrUploadNotFound = errors.New("upload not found")
	ErrIncomplete     = errors.New("upload incomplete")
	ErrBadChunk       = errors.New("chunk out of range")
)

const uploadTTL = 24 * time.Hour

type Upload struct {
	ID     string `json:"id"`
	UserID int64  `json:"-"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`

	mu       sync.Mutex
	tmp      string
	chunks   map[int64]int64 // offset -> length received
	received int64
	touched  time.Time
}

type Uploads struct {
	svc *Service
	mu  sync.Mutex
	m   map[string]*Upload
}

func NewUploads(svc *Service) *Uploads {
	u := &Uploads{svc: svc, m: map[string]*Upload{}}
	go u.janitor()
	return u
}

func (u *Uploads) janitor() {
	for range time.Tick(time.Hour) {
		u.mu.Lock()
		for id, up := range u.m {
			up.mu.Lock()
			stale := time.Since(up.touched) > uploadTTL
			up.mu.Unlock()
			if stale {
				os.Remove(up.tmp)
				delete(u.m, id)
			}
		}
		u.mu.Unlock()
	}
}

// Create reserves a sparse temp file of the final size.
func (u *Uploads) Create(userID int64, root, rel string, size int64) (*Upload, error) {
	if size < 0 {
		return nil, ErrBadChunk
	}
	if _, err := Resolve(root, rel); err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	rand.Read(b)
	id := hex.EncodeToString(b)
	tmp := filepath.Join(u.svc.TmpDir(), "up-"+id)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, err
	}
	err = f.Truncate(size)
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return nil, err
	}
	up := &Upload{ID: id, UserID: userID, Path: rel, Size: size, tmp: tmp, chunks: map[int64]int64{}, touched: time.Now()}
	u.mu.Lock()
	u.m[id] = up
	u.mu.Unlock()
	return up, nil
}

func (u *Uploads) Get(userID int64, id string) (*Upload, error) {
	u.mu.Lock()
	up := u.m[id]
	u.mu.Unlock()
	if up == nil || up.UserID != userID {
		return nil, ErrUploadNotFound
	}
	return up, nil
}

// WriteChunk streams r to the temp file at offset. length must match the body size.
func (u *Uploads) WriteChunk(up *Upload, offset, length int64, r io.Reader) error {
	if offset < 0 || length <= 0 || offset+length > up.Size {
		return ErrBadChunk
	}
	f, err := os.OpenFile(up.tmp, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	n, err := copyBig(io.NewOffsetWriter(f, offset), io.LimitReader(r, length))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != length {
		return ErrBadChunk
	}
	up.mu.Lock()
	if prev, ok := up.chunks[offset]; ok {
		up.received -= prev
	}
	up.chunks[offset] = n
	up.received += n
	up.touched = time.Now()
	up.mu.Unlock()
	return nil
}

// Offsets lists the chunk offsets received so far (for resuming).
func (up *Upload) Offsets() (offs []int64, received int64) {
	up.mu.Lock()
	defer up.mu.Unlock()
	for o := range up.chunks {
		offs = append(offs, o)
	}
	return offs, up.received
}

// Finish moves the completed temp file into place.
func (u *Uploads) Finish(up *Upload, root string, overwrite bool) error {
	up.mu.Lock()
	received := up.received
	up.mu.Unlock()
	if received != up.Size {
		return ErrIncomplete
	}
	abs, err := Resolve(root, up.Path)
	if err != nil || abs == filepath.Clean(root) {
		return ErrBadPath
	}
	if fi, err := os.Stat(abs); err == nil {
		if fi.IsDir() || !overwrite {
			return ErrExists
		}
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return err
	}
	u.svc.keepVersion(up.UserID, root, up.Path)
	if err := os.Rename(up.tmp, abs); err != nil {
		return err
	}
	u.mu.Lock()
	delete(u.m, up.ID)
	u.mu.Unlock()
	u.svc.InvalidateUsage(up.UserID)
	return nil
}

func (u *Uploads) Cancel(up *Upload) {
	u.mu.Lock()
	delete(u.m, up.ID)
	u.mu.Unlock()
	os.Remove(up.tmp)
}

// PendingBytes is the reserved size of a user's unfinished uploads (for quota).
func (u *Uploads) PendingBytes(userID int64) int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	var n int64
	for _, up := range u.m {
		if up.UserID == userID {
			n += up.Size
		}
	}
	return n
}
