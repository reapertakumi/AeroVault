// Package offsite keeps an encrypted copy of the newest backup in
// S3-compatible cloud storage (Backblaze B2, Cloudflare R2, AWS S3, Wasabi,
// MinIO...), so a dead SD card, a fire or a theft does not take the files
// with it. Everything is encrypted on the Pi with a passphrase that never
// leaves it: the storage provider only sees random names and noise.
//
// Only what changed since the last run is uploaded. The copy mirrors the
// newest snapshot: files deleted at home are deleted there too (the
// snapshots on the backup disk keep the history).
package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Objects bigger than this need multipart uploads, which we do not do.
const maxObject = 5<<30 - 64<<20

type Config struct {
	Enabled    bool   `json:"enabled"`
	Endpoint   string `json:"endpoint"`
	Region     string `json:"region"`
	Bucket     string `json:"bucket"`
	Prefix     string `json:"prefix"`
	AccessKey  string `json:"accessKey"`
	SecretKey  string `json:"secretKey,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

// Status is what the admin page shows.
type Status struct {
	Running  bool   `json:"running"`
	Phase    string `json:"phase,omitempty"`
	Done     int64  `json:"done"`
	Total    int64  `json:"total"`
	Bytes    int64  `json:"bytes"`
	LastAt   int64  `json:"lastAt"`
	LastOK   bool   `json:"lastOk"`
	LastText string `json:"lastText"`
	Snapshot string `json:"snapshot,omitempty"`
	Files    int64  `json:"files"`
	Stored   int64  `json:"stored"` // bytes of plaintext in the copy
	Uploaded int64  `json:"uploaded"`
	Skipped  int64  `json:"skipped"`
}

type entry struct {
	Obj  string `json:"o"`
	Size int64  `json:"s"`
	MNs  int64  `json:"m"`
}

type manifest struct {
	Version  int              `json:"version"`
	Snapshot string           `json:"snapshot"`
	At       int64            `json:"at"`
	DB       string           `json:"db"`
	Files    map[string]entry `json:"files"`
	// Salt of the copy this belongs to (local state only): another bucket,
	// folder or passphrase has another one.
	Salt string `json:"salt,omitempty"`
}

type header struct {
	Version int    `json:"version"`
	Salt    string `json:"salt"`
	Check   string `json:"check"` // hex: "aerovault" encrypted, to tell a wrong passphrase at once
}

// rekey is what is needed after the passphrase was changed: the old ones, to
// recognise the copy as ours, and the header the new copy will get.
type rekey struct {
	Old  []string `json:"old"`
	Next *header  `json:"next,omitempty"`
}

type Service struct {
	db      *sql.DB
	dataDir string

	mu     sync.Mutex
	status Status
	keyFor string // passphrase|salt the cached key belongs to
	key    []byte
}

func New(db *sql.DB, dataDir string) *Service {
	s := &Service{db: db, dataDir: dataDir}
	var detail string
	db.QueryRow(`SELECT last_at, last_ok, last_text, detail FROM offsite WHERE id=1`).Scan(&s.status.LastAt, &s.status.LastOK, &s.status.LastText, &detail)
	json.Unmarshal([]byte(detail), &s.status)
	s.status.Running, s.status.Phase = false, ""
	return s
}

var prefixRe = regexp.MustCompile(`^[A-Za-z0-9/_.-]{0,100}$`)

func (s *Service) Get() Config {
	var c Config
	s.db.QueryRow(`SELECT enabled, endpoint, region, bucket, prefix, access_key, secret_key, passphrase FROM offsite WHERE id=1`).
		Scan(&c.Enabled, &c.Endpoint, &c.Region, &c.Bucket, &c.Prefix, &c.AccessKey, &c.SecretKey, &c.Passphrase)
	return c
}

// Set saves the settings. Empty secret key or passphrase keep the old ones.
func (s *Service) Set(c Config) error {
	old := s.Get()
	if c.SecretKey == "" {
		c.SecretKey = old.SecretKey
	}
	if c.Passphrase == "" {
		c.Passphrase = old.Passphrase
	}
	c.Endpoint, c.Bucket, c.Region = strings.TrimSpace(c.Endpoint), strings.TrimSpace(c.Bucket), strings.TrimSpace(c.Region)
	if c.Enabled {
		if c.Endpoint == "" || c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
			return errors.New("fill in the endpoint, bucket and keys")
		}
		if len(c.Passphrase) < 12 {
			return errors.New("the passphrase needs at least 12 characters")
		}
		if _, err := newS3(c); err != nil {
			return err
		}
	}
	if !prefixRe.MatchString(c.Prefix) || strings.Contains(c.Prefix, "..") {
		return errors.New("the folder may only have letters, digits, / _ . -")
	}
	if old.Passphrase != "" && c.Passphrase != old.Passphrase {
		// a new passphrase cannot read the old copy: the next run makes a
		// fresh one and then removes the old
		rk := s.loadRekey()
		rk.Old, rk.Next = append(rk.Old, old.Passphrase), nil
		s.saveFile(s.rekeyPath(), rk)
		os.Remove(s.statePath())
	}
	_, err := s.db.Exec(`INSERT INTO offsite(id, enabled, endpoint, region, bucket, prefix, access_key, secret_key, passphrase) VALUES(1,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled, endpoint=excluded.endpoint, region=excluded.region, bucket=excluded.bucket,
		prefix=excluded.prefix, access_key=excluded.access_key, secret_key=excluded.secret_key, passphrase=excluded.passphrase`,
		c.Enabled, c.Endpoint, c.Region, c.Bucket, c.Prefix, c.AccessKey, c.SecretKey, c.Passphrase)
	return err
}

func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Service) statePath() string { return filepath.Join(s.dataDir, "offsite-state.json") }

func (s *Service) rekeyPath() string { return filepath.Join(s.dataDir, "offsite-rekey.json") }

func (s *Service) loadRekey() rekey {
	var rk rekey
	if b, err := os.ReadFile(s.rekeyPath()); err == nil {
		json.Unmarshal(b, &rk)
	}
	return rk
}

func (s *Service) saveFile(path string, v any) {
	b, _ := json.Marshal(v)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, path)
	}
}

func (s *Service) setPhase(p string) {
	s.mu.Lock()
	s.status.Phase = p
	s.mu.Unlock()
}

func (s *Service) finish(ok bool, text string) {
	s.mu.Lock()
	s.status.Running, s.status.Phase = false, ""
	s.status.LastAt, s.status.LastOK, s.status.LastText = time.Now().Unix(), ok, text
	st := s.status
	s.mu.Unlock()
	detail, _ := json.Marshal(map[string]any{"snapshot": st.Snapshot, "files": st.Files, "stored": st.Stored, "uploaded": st.Uploaded, "skipped": st.Skipped})
	s.db.Exec(`UPDATE offsite SET last_at=?, last_ok=?, last_text=?, detail=? WHERE id=1`, st.LastAt, ok, text, string(detail))
	if ok {
		log.Printf("offsite: %s", text)
	} else {
		log.Printf("offsite failed: %s", text)
	}
}

const headerName = "aerovault-offsite.json"

func newHeader() header {
	salt := make([]byte, 16)
	rand.Read(salt)
	return header{Version: 1, Salt: hex.EncodeToString(salt)}
}

// deriveFor derives the key for a passphrase and header, and remembers it.
func (s *Service) deriveFor(pass string, h header) []byte {
	salt, _ := hex.DecodeString(h.Salt)
	id := pass + "|" + h.Salt
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keyFor != id {
		s.key, s.keyFor = deriveKey(pass, salt), id
	}
	return s.key
}

func (h header) opens(key []byte) bool {
	raw, _ := hex.DecodeString(h.Check)
	var out bytes.Buffer
	_, err := decrypt(key, "check", bytes.NewReader(raw), &out)
	return err == nil && out.String() == "aerovault"
}

func putHeader(ctx context.Context, cl *s3, key []byte, h header) error {
	var b bytes.Buffer
	er, _ := newEncReader(key, "check", strings.NewReader("aerovault"), 9)
	io.Copy(&b, er)
	h.Check = hex.EncodeToString(b.Bytes())
	j, _ := json.Marshal(h)
	return cl.put(ctx, headerName, bytes.NewReader(j), int64(len(j)))
}

// copyAt is an opened off-site copy.
type copyAt struct {
	cl     *s3
	key    []byte
	h      header
	oldKey []byte // the passphrase was changed: the copy that is there has this key
}

// open connects and reads (or, for a new copy, writes) the header with the
// key's salt, and derives the key.
func (s *Service) open(ctx context.Context, c Config, create bool) (*copyAt, error) {
	cl, err := newS3(c)
	if err != nil {
		return nil, err
	}
	var h header
	rc, err := cl.get(ctx, headerName)
	switch {
	case errors.Is(err, ErrNotFound):
		if !create {
			return nil, errors.New("no AeroVault copy found in that bucket and folder")
		}
		h = newHeader()
	case err != nil:
		return nil, err
	default:
		err = json.NewDecoder(io.LimitReader(rc, 4096)).Decode(&h)
		rc.Close()
		if err != nil {
			return nil, errors.New("the copy's header is damaged")
		}
	}
	key := s.deriveFor(c.Passphrase, h)
	if h.Check == "" {
		if err := putHeader(ctx, cl, key, h); err != nil {
			return nil, err
		}
		return &copyAt{cl: cl, key: key, h: h}, nil
	}
	if h.opens(key) {
		return &copyAt{cl: cl, key: key, h: h}, nil
	}
	if create { // made with a passphrase this server used before?
		rk := s.loadRekey()
		salt, _ := hex.DecodeString(h.Salt)
		for i := len(rk.Old) - 1; i >= 0; i-- {
			oldKey := deriveKey(rk.Old[i], salt)
			if !h.opens(oldKey) {
				continue
			}
			if rk.Next == nil {
				n := newHeader()
				rk.Next = &n
				s.saveFile(s.rekeyPath(), rk)
			}
			return &copyAt{cl: cl, key: s.deriveFor(c.Passphrase, *rk.Next), h: *rk.Next, oldKey: oldKey}, nil
		}
	}
	return nil, errors.New("wrong passphrase: this copy was made with another one. To start a new copy, choose another folder")
}

// Test checks the settings: the bucket can be reached, written and read.
func (s *Service) Test(ctx context.Context) error {
	c := s.Get()
	if c.Endpoint == "" {
		return errors.New("save the settings first")
	}
	at, err := s.open(ctx, c, true)
	if err != nil {
		return err
	}
	cl, key := at.cl, at.key
	if err := cl.list(ctx); err != nil {
		return err
	}
	data := []byte("test " + time.Now().String())
	er, _ := newEncReader(key, "test", bytes.NewReader(data), int64(len(data)))
	if err := cl.put(ctx, "test.ave", er, sealedSize(int64(len(data)))); err != nil {
		return err
	}
	rc, err := cl.get(ctx, "test.ave")
	if err != nil {
		return err
	}
	defer rc.Close()
	var out bytes.Buffer
	if _, err := decrypt(key, "test", rc, &out); err != nil || !bytes.Equal(out.Bytes(), data) {
		return errors.New("wrote a test file but could not read it back")
	}
	return cl.del(ctx, "test.ave")
}

func newObj() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) putFile(ctx context.Context, cl *s3, key []byte, name, path string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	er, err := newEncReader(key, name, f, size)
	if err != nil {
		return err
	}
	return cl.put(ctx, name, er, sealedSize(size))
}

func (s *Service) putJSON(ctx context.Context, cl *s3, key []byte, name string, v any) error {
	j, _ := json.Marshal(v)
	er, _ := newEncReader(key, name, bytes.NewReader(j), int64(len(j)))
	return cl.put(ctx, name, er, sealedSize(int64(len(j))))
}

// remoteState reads the list of files that is part of the copy.
func remoteState(ctx context.Context, cl *s3, key []byte) (*manifest, error) {
	rc, err := cl.get(ctx, "manifest.ave")
	if errors.Is(err, ErrNotFound) {
		return &manifest{Files: map[string]entry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var b bytes.Buffer
	m := &manifest{}
	if _, err := decrypt(key, "manifest.ave", rc, &b); err != nil || json.Unmarshal(b.Bytes(), m) != nil || m.Files == nil {
		return &manifest{Files: map[string]entry{}}, nil // damaged: send everything again
	}
	return m, nil
}

// loadState tells what this copy already holds. The local list also knows
// what an interrupted run sent, but counts only for the copy it is of.
func (s *Service) loadState(ctx context.Context, at *copyAt) (*manifest, error) {
	m := &manifest{}
	if b, err := os.ReadFile(s.statePath()); err == nil && json.Unmarshal(b, m) == nil && m.Files != nil && m.Salt == at.h.Salt {
		return m, nil
	}
	if at.oldKey != nil {
		return &manifest{Files: map[string]entry{}}, nil // nothing with the new key yet
	}
	return remoteState(ctx, at.cl, at.key)
}

// Sync brings the off-site copy up to date with a snapshot directory
// (BackupDir/<name>, holding aerovault.db and files/).
func (s *Service) Sync(ctx context.Context, snapDir string) error {
	c := s.Get()
	if !c.Enabled {
		return nil
	}
	s.mu.Lock()
	if s.status.Running {
		s.mu.Unlock()
		return errors.New("already running")
	}
	s.status = Status{Running: true, Phase: "connecting", LastAt: s.status.LastAt, LastOK: s.status.LastOK, LastText: s.status.LastText,
		Snapshot: filepath.Base(snapDir)}
	s.mu.Unlock()
	unlock, ok := lock(filepath.Join(s.dataDir, "offsite.lock"))
	err := errors.New("another off-site copy is running")
	if ok {
		err = s.sync(ctx, c, snapDir)
		unlock()
	}
	if err != nil {
		s.finish(false, err.Error())
	}
	return err
}

func (s *Service) sync(ctx context.Context, c Config, snapDir string) error {
	at, err := s.open(ctx, c, true)
	if err != nil {
		return err
	}
	cl, key := at.cl, at.key
	old, err := s.loadState(ctx, at)
	if err != nil {
		return err
	}
	var before *manifest // the copy with the old passphrase
	if at.oldKey != nil {
		if before, err = remoteState(ctx, cl, at.oldKey); err != nil {
			return err
		}
	}
	next := &manifest{Version: 1, Snapshot: filepath.Base(snapDir), At: time.Now().Unix(), Files: map[string]entry{}}

	s.setPhase("comparing")
	type todo struct {
		rel, path string
		size, mns int64
	}
	var work []todo
	var skipped, stored int64
	root := filepath.Join(snapDir, "files")
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if info.Size() > maxObject {
			skipped++
			return nil
		}
		stored += info.Size()
		if e, ok := old.Files[rel]; ok && e.Size == info.Size() && e.MNs == info.ModTime().UnixNano() {
			next.Files[rel] = e
			return nil
		}
		work = append(work, todo{rel, p, info.Size(), info.ModTime().UnixNano()})
		return nil
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.status.Phase, s.status.Total, s.status.Files, s.status.Stored, s.status.Skipped = "uploading", int64(len(work)), int64(len(next.Files)+len(work)), stored, skipped
	s.mu.Unlock()

	var uploaded int64
	for _, w := range work {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := "f/" + newObj()
		if err := s.putFile(ctx, cl, key, name, w.path, w.size); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return fmt.Errorf("%s: %w", w.rel, err)
		}
		next.Files[w.rel] = entry{Obj: name, Size: w.size, MNs: w.mns}
		uploaded += w.size
		s.mu.Lock()
		s.status.Done++
		s.status.Bytes = uploaded
		s.mu.Unlock()
		// save progress now and then, so an interrupted run resumes
		if s.status.Done%200 == 0 {
			s.saveState(mergeState(old, next), at.h.Salt)
		}
	}

	s.setPhase("database")
	dbPath := filepath.Join(snapDir, "aerovault.db")
	if fi, err := os.Stat(dbPath); err == nil {
		next.DB = "db/" + newObj()
		if err := s.putFile(ctx, cl, key, next.DB, dbPath, fi.Size()); err != nil {
			return fmt.Errorf("database: %w", err)
		}
	}
	s.setPhase("finishing")
	if err := s.putJSON(ctx, cl, key, "manifest.ave", next); err != nil {
		return err
	}
	if at.oldKey != nil { // everything is there: the new copy takes over
		if err := putHeader(ctx, cl, key, at.h); err != nil {
			return err
		}
		os.Remove(s.rekeyPath())
	}
	s.saveState(next, at.h.Salt)

	// remove what the new manifest no longer uses
	keep := map[string]bool{next.DB: true}
	for _, e := range next.Files {
		keep[e.Obj] = true
	}
	gone := []string{}
	for _, m := range []*manifest{old, before} {
		if m == nil {
			continue
		}
		if m.DB != "" && !keep[m.DB] {
			gone = append(gone, m.DB)
		}
		for _, e := range m.Files {
			if !keep[e.Obj] {
				gone = append(gone, e.Obj)
			}
		}
	}
	for _, o := range gone {
		if err := cl.del(ctx, o); err != nil {
			log.Printf("offsite: delete %s: %v", o, err)
		}
	}
	s.mu.Lock()
	s.status.Uploaded = uploaded
	s.mu.Unlock()
	text := fmt.Sprintf("%d files up to date, %d sent (%s)", len(next.Files), len(work), human(uploaded))
	if skipped > 0 {
		text += fmt.Sprintf(", %d over 5 GB skipped", skipped)
	}
	s.finish(true, text)
	return nil
}

// mergeState is what is safely uploaded so far: the old copy plus new uploads.
func mergeState(old, next *manifest) *manifest {
	m := &manifest{Version: 1, DB: old.DB, Files: map[string]entry{}}
	for k, v := range old.Files {
		m.Files[k] = v
	}
	for k, v := range next.Files {
		m.Files[k] = v
	}
	return m
}

func (s *Service) saveState(m *manifest, salt string) {
	c := *m
	c.Salt = salt
	s.saveFile(s.statePath(), &c)
}

func human(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// Restore downloads and decrypts the whole copy into dest (dest/aerovault.db
// and dest/files/...). progress, if set, is told about each file.
func Restore(ctx context.Context, c Config, dest string, progress func(rel string, done, total int)) error {
	s := &Service{}
	at, err := s.open(ctx, c, false)
	if err != nil {
		return err
	}
	cl, key := at.cl, at.key
	rc, err := cl.get(ctx, "manifest.ave")
	if err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	var b bytes.Buffer
	_, err = decrypt(key, "manifest.ave", rc, &b)
	rc.Close()
	if err != nil {
		return err
	}
	var m manifest
	if err := json.Unmarshal(b.Bytes(), &m); err != nil {
		return err
	}
	get := func(obj, path string) error {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return err
		}
		rc, err := cl.get(ctx, obj)
		if err != nil {
			return err
		}
		defer rc.Close()
		tmp := path + ".part"
		f, err := os.Create(tmp)
		if err != nil {
			return err
		}
		_, err = decrypt(key, obj, rc, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(tmp)
			return err
		}
		return os.Rename(tmp, path)
	}
	if m.DB != "" {
		if err := get(m.DB, filepath.Join(dest, "aerovault.db")); err != nil {
			return fmt.Errorf("database: %w", err)
		}
	}
	i := 0
	for rel, e := range m.Files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		clean := filepath.Clean("/" + rel)
		if strings.Contains(rel, "..") {
			continue
		}
		p := filepath.Join(dest, "files", clean)
		if err := get(e.Obj, p); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		os.Chtimes(p, time.Unix(0, e.MNs), time.Unix(0, e.MNs))
		i++
		if progress != nil {
			progress(rel, i, len(m.Files))
		}
	}
	return nil
}
