package files

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// HashBlock is the block size of ContentHash.
const HashBlock = 4 << 20

// ContentHash fingerprints a file's contents: the SHA-256 of the SHA-256s of
// its 4 MiB blocks, in hex. Browsers can compute the same thing block by
// block with their built-in SHA-256, without loading a big file into memory,
// so an upload can be checked against the original on the computer.
func ContentHash(r io.Reader) (string, error) {
	outer := sha256.New()
	buf := make([]byte, HashBlock)
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			h := sha256.Sum256(buf[:n])
			outer.Write(h[:])
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(outer.Sum(nil)), nil
}

// Hashes computes content hashes of stored files. It reads every file each
// time on purpose: damage on the disk keeps a file's size and date, and a
// check must find it.
type Hashes struct {
	sem chan struct{} // files read at once, so checks don't starve the Pi
}

func NewHashes() *Hashes { return &Hashes{sem: make(chan struct{}, 2)} }

// Hash returns the content hash of the regular file at abs, and its size.
func (h *Hashes) Hash(abs string) (string, int64, error) {
	fi, err := os.Lstat(abs)
	if err != nil {
		return "", 0, err
	}
	if !fi.Mode().IsRegular() {
		return "", 0, ErrNotExist
	}
	h.sem <- struct{}{}
	defer func() { <-h.sem }()
	f, err := os.Open(abs)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	sum, err := ContentHash(f)
	if err != nil {
		return "", 0, err
	}
	return sum, fi.Size(), nil
}

// TreeFile is a file somewhere below a folder.
type TreeFile struct {
	Path  string `json:"path"` // relative to the folder, with /
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // unix ms
}

// Tree lists every file below the folder rel, up to max of them.
func (s *Service) Tree(root, rel string, max int) (out []TreeFile, truncated bool, err error) {
	abs, err := Resolve(root, rel)
	if err != nil {
		return nil, false, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return nil, false, err
	}
	if !fi.IsDir() {
		return nil, false, ErrBadPath
	}
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == abs {
				return err
			}
			return nil // unreadable folder: skip it
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if len(out) >= max {
			truncated = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		r, _ := filepath.Rel(abs, p)
		out = append(out, TreeFile{Path: filepath.ToSlash(r), Size: info.Size(), MTime: info.ModTime().UnixMilli()})
		return nil
	})
	return out, truncated, err
}
