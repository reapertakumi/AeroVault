// Package files manages each user's file tree on disk.
// Every user owns DataDir/files/<userID>/, a plain directory tree, so WebDAV,
// backups and manual migration can all work on ordinary files.
package files

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrBadPath  = errors.New("invalid path")
	ErrExists   = errors.New("already exists")
	ErrQuota    = errors.New("quota exceeded")
	ErrNotExist = fs.ErrNotExist
)

type Service struct {
	dataDir string

	// Index, if set, makes searching inside documents fast.
	Index *Index

	usageMu sync.Mutex
	usage   map[int64]usageEntry

	counts counter

	// placing is held from checking that a name is free until the file is
	// there, so two uploads of one name cannot both think it is theirs.
	placing sync.Mutex

	// Set by NewTrash and NewVersions. Both count toward a user's usage, and
	// versions keep the old content of files that are replaced.
	trash    *Trash
	versions *Versions
}

type usageEntry struct {
	bytes int64
	at    time.Time
}

type Entry struct {
	Name     string  `json:"name"`
	IsDir    bool    `json:"isDir"`
	Size     int64   `json:"size"`
	ModTime  int64   `json:"mtime"`
	Color    string  `json:"color,omitempty"`    // folders: chosen color
	Icon     string  `json:"icon,omitempty"`     // folders: chosen icon
	Versions int     `json:"versions,omitempty"` // files: older versions kept
	Starred  bool    `json:"starred,omitempty"`
	Items    *int    `json:"items,omitempty"` // folders: how many things are in it
	Tags     []int64 `json:"tags,omitempty"`  // the user's tags on it
}

func New(dataDir string) (*Service, error) {
	s := &Service{dataDir: dataDir, usage: map[int64]usageEntry{}}
	for _, d := range []string{s.FilesDir(), s.TmpDir()} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// CleanTmp removes temp files a crash or restart left behind. Only the server
// may do this, when it starts: commands run next to it (aerovault backup...)
// would take away the uploads it is busy with.
func (s *Service) CleanTmp() {
	if ents, err := os.ReadDir(s.TmpDir()); err == nil {
		for _, e := range ents {
			os.RemoveAll(filepath.Join(s.TmpDir(), e.Name()))
		}
	}
}

func (s *Service) FilesDir() string { return filepath.Join(s.dataDir, "files") }
func (s *Service) TmpDir() string   { return filepath.Join(s.dataDir, "tmp") }

// UserRoot returns (and creates) the user's root directory.
func (s *Service) UserRoot(userID int64) (string, error) {
	root := filepath.Join(s.FilesDir(), strconv.FormatInt(userID, 10))
	return root, os.MkdirAll(root, 0o750)
}

func (s *Service) DeleteUserFiles(userID int64) error {
	s.InvalidateUsage(userID)
	return os.RemoveAll(filepath.Join(s.FilesDir(), strconv.FormatInt(userID, 10)))
}

// CleanRel normalises a user-supplied path to "/a/b" form.
func CleanRel(rel string) (string, error) {
	if strings.ContainsRune(rel, 0) || strings.Contains(rel, "\\") {
		return "", ErrBadPath
	}
	c := path.Clean("/" + rel)
	for _, seg := range strings.Split(c, "/") {
		if seg == ".." {
			return "", ErrBadPath
		}
	}
	return c, nil
}

// Resolve maps a user-relative path to an absolute path inside root,
// rejecting anything that would escape it.
func Resolve(root, rel string) (string, error) {
	c, err := CleanRel(rel)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(root, filepath.FromSlash(c))
	r := filepath.Clean(root)
	if abs != r && !strings.HasPrefix(abs, r+string(filepath.Separator)) {
		return "", ErrBadPath
	}
	return abs, nil
}

// ValidName rejects names that are empty or contain separators.
func ValidName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\\x00")
}

func (s *Service) List(root, rel string) ([]Entry, error) {
	abs, err := Resolve(root, rel)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	start := time.Now()
	for _, d := range des {
		fi, err := d.Info()
		if err != nil {
			continue
		}
		e := Entry{Name: d.Name(), IsDir: d.IsDir(), ModTime: fi.ModTime().Unix()}
		if !e.IsDir {
			e.Size = fi.Size()
		} else if time.Since(start) < countBudget {
			e.Items = s.CountItems(filepath.Join(abs, d.Name()), fi)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (s *Service) Mkdir(root, rel string) error {
	abs, err := Resolve(root, rel)
	if err != nil {
		return err
	}
	if abs == filepath.Clean(root) {
		return ErrBadPath
	}
	if _, err := os.Stat(abs); err == nil {
		return ErrExists
	}
	return os.MkdirAll(abs, 0o750)
}

func (s *Service) Move(root, from, to string) error {
	a, err := Resolve(root, from)
	if err != nil {
		return err
	}
	b, err := Resolve(root, to)
	if err != nil {
		return err
	}
	r := filepath.Clean(root)
	if a == r || b == r {
		return ErrBadPath
	}
	if strings.HasPrefix(b, a+string(filepath.Separator)) {
		return fmt.Errorf("%w: cannot move a folder into itself", ErrBadPath)
	}
	if _, err := os.Stat(a); err != nil {
		return err
	}
	s.placing.Lock()
	defer s.placing.Unlock()
	if _, err := os.Stat(b); err == nil {
		return ErrExists
	}
	if err := os.MkdirAll(filepath.Dir(b), 0o750); err != nil {
		return err
	}
	return os.Rename(a, b)
}

func (s *Service) Delete(userID int64, root, rel string) error {
	abs, err := Resolve(root, rel)
	if err != nil {
		return err
	}
	if abs == filepath.Clean(root) {
		return ErrBadPath
	}
	if _, err := os.Lstat(abs); err != nil {
		return err
	}
	s.InvalidateUsage(userID)
	return os.RemoveAll(abs)
}

// Usage returns bytes used by a user, cached for a minute.
func (s *Service) Usage(userID int64) (int64, error) {
	s.usageMu.Lock()
	e, ok := s.usage[userID]
	s.usageMu.Unlock()
	if ok && time.Since(e.at) < time.Minute {
		return e.bytes, nil
	}
	root, err := s.UserRoot(userID)
	if err != nil {
		return 0, err
	}
	var total int64
	filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	if s.trash != nil {
		total += s.trash.Bytes(userID)
	}
	if s.versions != nil {
		total += s.versions.Bytes(userID)
	}
	s.usageMu.Lock()
	s.usage[userID] = usageEntry{bytes: total, at: time.Now()}
	s.usageMu.Unlock()
	return total, nil
}

func (s *Service) AddUsage(userID, delta int64) {
	s.usageMu.Lock()
	if e, ok := s.usage[userID]; ok {
		e.bytes += delta
		s.usage[userID] = e
	}
	s.usageMu.Unlock()
}

func (s *Service) InvalidateUsage(userID int64) {
	s.usageMu.Lock()
	delete(s.usage, userID)
	s.usageMu.Unlock()
}

// CheckQuota returns ErrQuota if adding n bytes would exceed quota (0 = unlimited).
func (s *Service) CheckQuota(userID, quota, n int64) error {
	if quota <= 0 {
		return nil
	}
	used, err := s.Usage(userID)
	if err != nil {
		return err
	}
	if used+n > quota {
		return ErrQuota
	}
	return nil
}

// keepVersion keeps the current content of rel as a version, just before a
// new file is renamed over it.
func (s *Service) keepVersion(userID int64, root, rel string) {
	if s.versions == nil {
		return
	}
	if err := s.versions.Archive(userID, root, rel, true); err != nil {
		log.Printf("versions: keep %s: %v", rel, err)
	}
}

// WriteStream streams r into rel atomically (temp file + rename). No buffering in RAM.
func (s *Service) WriteStream(userID int64, root, rel string, r io.Reader) (int64, error) {
	abs, err := Resolve(root, rel)
	if err != nil || abs == filepath.Clean(root) {
		return 0, ErrBadPath
	}
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		return 0, ErrExists
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return 0, err
	}
	tmp, n, err := s.Spool(r)
	if err != nil {
		return n, err
	}
	if err := s.Place(userID, root, rel, tmp, true); err != nil {
		os.Remove(tmp)
		return n, err
	}
	return n, nil
}

// Spool streams r into a temp file on the same disk, for Place. On an error
// nothing is left behind.
func (s *Service) Spool(r io.Reader) (tmp string, n int64, err error) {
	f, err := os.CreateTemp(s.TmpDir(), "put-*")
	if err != nil {
		return "", 0, err
	}
	n, err = copyBig(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", n, err
	}
	return f.Name(), n, nil
}

// Place moves a finished file on the same disk to rel. A file that is there
// is kept as a version and replaced with overwrite, else it is ErrExists.
func (s *Service) Place(userID int64, root, rel, tmp string, overwrite bool) error {
	abs, err := Resolve(root, rel)
	if err != nil || abs == filepath.Clean(root) {
		return ErrBadPath
	}
	s.placing.Lock()
	defer s.placing.Unlock()
	if fi, err := os.Stat(abs); err == nil && (fi.IsDir() || !overwrite) {
		return ErrExists
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return err
	}
	s.keepVersion(userID, root, rel)
	if err := os.Rename(tmp, abs); err != nil {
		return err
	}
	s.InvalidateUsage(userID)
	return nil
}
