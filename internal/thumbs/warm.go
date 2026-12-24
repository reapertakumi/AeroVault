package thumbs

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Thumbnails are made ahead of time, so a folder or the photo timeline shows
// pictures at once instead of waiting for the Pi the first time:
//   - every photo uploaded (web or WebDAV) is queued right away;
//   - once after start, all photos without a thumbnail are found and made,
//     slowly, which covers files copied in some other way.
//
// One background worker does this, and it steps aside whenever someone is
// waiting for a thumbnail, so browsing stays as fast as it can be.

type warmJob struct {
	userID int64
	rel    string
	abs    string
}

type warmer struct {
	fresh   chan warmJob // just uploaded: first
	backlog chan warmJob // found by the scan
	made    atomic.Int64
}

// Warm queues a just-written file for a thumbnail. It never blocks; when
// the queue is full the thumbnail is made when it is first shown instead.
func (s *Service) Warm(userID int64, rel, abs string) {
	if !s.canWarm(abs) {
		return
	}
	select {
	case s.warm.fresh <- warmJob{userID, rel, abs}:
	default:
	}
}

// canWarm: a picture Go can read, or a video when there is something to take
// a still from it.
func (s *Service) canWarm(name string) bool {
	return decodable(name) || (s.Poster != nil && Kind(name) == "video")
}

// box is the size a file's grid picture is kept under.
func box(name string) int {
	if Kind(name) == "video" {
		return 0
	}
	return Thumb
}

// RunWarmer makes queued thumbnails until ctx ends. scan lists the users'
// file roots (userID -> folder) for the one-time catch-up after start; it
// may be nil.
func (s *Service) RunWarmer(ctx context.Context, roots func() map[int64]string, scanAfter time.Duration) {
	if roots != nil {
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(scanAfter):
			}
			n := s.scan(ctx, roots())
			if n > 0 {
				log.Printf("thumbnails: made %d missing ones in the background", n)
			}
			for { // and once a day the ones nothing uses are removed
				if n := s.Clean(ctx, roots()); n > 0 {
					log.Printf("thumbnails: removed %d old ones", n)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(24 * time.Hour):
				}
			}
		}()
	}
	for {
		var j warmJob
		select {
		case <-ctx.Done():
			return
		case j = <-s.warm.fresh:
		default:
			select {
			case <-ctx.Done():
				return
			case j = <-s.warm.fresh:
			case j = <-s.warm.backlog:
			}
		}
		// let anyone browsing go first
		for s.busy.Load() > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		}
		fi, err := os.Stat(j.abs)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if _, err := os.Stat(s.cachePath(j.userID, j.rel, fi, box(j.rel))); err == nil {
			continue
		}
		if _, err := s.get(j.userID, j.rel, j.abs, fi, Thumb, false); err == nil {
			s.warm.made.Add(1)
		} else if errors.Is(err, ErrLater) {
			time.AfterFunc(time.Minute, func() { s.Warm(j.userID, j.rel, j.abs) })
		}
	}
}

// Clean removes thumbnails that belong to nothing any more: of files that
// were changed, moved or deleted, and of deleted users. Returns how many.
func (s *Service) Clean(ctx context.Context, roots map[int64]string) int {
	n := 0
	old := time.Now().Add(-24 * time.Hour) // one just made may be of a file just moved
	for userID, root := range roots {
		root = filepath.Clean(root)
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			continue
		}
		keep := map[string]bool{}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil || d.IsDir() || Kind(d.Name()) == "" {
				return ctx.Err()
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = "/" + filepath.ToSlash(rel)
			for _, b := range []int{0, Thumb, Preview} {
				keep[filepath.Base(s.cachePath(userID, rel, fi, b))] = true
			}
			return nil
		})
		if err != nil {
			continue // not all files could be seen: leave this user's alone
		}
		filepath.WalkDir(filepath.Join(s.dir, strconv.FormatInt(userID, 10)), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || keep[d.Name()] {
				return ctx.Err()
			}
			if fi, err := d.Info(); err == nil && fi.ModTime().Before(old) && os.Remove(p) == nil {
				n++
			}
			return ctx.Err()
		})
	}
	return n
}

// scan queues every photo without a thumbnail and returns how many.
func (s *Service) scan(ctx context.Context, roots map[int64]string) int {
	n := 0
	for userID, root := range roots {
		root = filepath.Clean(root)
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || ctx.Err() != nil {
				return ctx.Err()
			}
			if strings.HasPrefix(d.Name(), ".") && p != root {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !s.canWarm(d.Name()) {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = "/" + filepath.ToSlash(rel)
			p2 := s.cachePath(userID, rel, fi, box(rel))
			if _, err := os.Stat(p2); err == nil {
				return nil
			}
			if _, bad := s.noPoster.Load(p2); bad {
				return nil
			}
			n++
			select {
			case s.warm.backlog <- warmJob{userID, rel, p}:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		})
	}
	return n
}

// Made is how many thumbnails the background worker has made.
func (s *Service) Made() int64 {
	return s.warm.made.Load()
}
