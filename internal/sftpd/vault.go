package sftpd

import (
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/files"
)

var errStopped = errors.New("AeroVault stopped this device from changing files because it deleted or overwrote a great many of them. If that was you, allow it again in Settings > Security.")

// vault is one connection's view of the user's files. Deleting puts things in
// the trash and overwriting a file keeps the old content as a version.
type vault struct {
	s      *Server
	user   atomic.Pointer[auth.User]
	root   string
	client Client

	mu   sync.Mutex
	open map[string]*upload // files being written, by path
}

// plain hides where on the disk the files are.
func plain(err error) error {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		return pe.Err
	case errors.As(err, &le):
		return le.Err
	case errors.Is(err, files.ErrBadPath):
		return sftp.ErrSSHFxPermissionDenied
	}
	return err
}

func (v *vault) blocked() bool {
	g := v.s.Guard
	return g != nil && g.Blocked(v.user.Load().ID, v.client.IP, v.client.Agent)
}

// destructive tells the ransomware guard.
func (v *vault) destructive() {
	if g := v.s.Guard; g != nil {
		g.Note(v.user.Load().ID, v.client.IP, v.client.Agent, v.client.Device)
	}
}

func (v *vault) act(action, p, to string, size int64) {
	if v.s.Activity != nil {
		v.s.Activity(v.user.Load().ID, v.client, action, p, to, size)
	}
}

func (v *vault) uploading(p string) *upload {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.open[p]
}

// ---------- reading ----------

func (v *vault) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	abs, err := files.Resolve(v.root, r.Filepath)
	if err != nil {
		return nil, plain(err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return nil, plain(err)
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a file")
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, plain(err)
	}
	return f, nil
}

type infos []os.FileInfo

func (l infos) ListAt(out []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(out, l[off:])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

type namedInfo struct {
	os.FileInfo
	name string
}

func (i namedInfo) Name() string { return i.name }

func (v *vault) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	abs, err := files.Resolve(v.root, r.Filepath)
	if err != nil {
		return nil, plain(err)
	}
	switch r.Method {
	case "Stat":
		// a file this app is still sending is not in its place yet
		if u := v.uploading(r.Filepath); u != nil {
			if fi, err := u.f.Stat(); err == nil {
				return infos{namedInfo{fi, path.Base(r.Filepath)}}, nil
			}
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return nil, plain(err)
		}
		if r.Filepath == "/" {
			fi = namedInfo{fi, "/"} // not the user's number
		}
		return infos{fi}, nil
	case "List":
		des, err := os.ReadDir(abs)
		if err != nil {
			return nil, plain(err)
		}
		out := make(infos, 0, len(des))
		for _, d := range des {
			if fi, err := d.Info(); err == nil {
				out = append(out, fi)
			}
		}
		return out, nil
	}
	return nil, sftp.ErrSSHFxOpUnsupported
}

// ---------- writing ----------

// upload is a file being written. It takes its place, with the old content
// kept as a version, when the app closes it; one that was cut off never
// shows up.
type upload struct {
	v    *vault
	name string
	f    *os.File

	mu    sync.Mutex
	size  int64
	left  int64 // most bytes it may hold, -1 without a limit
	dirty bool
	err   error
	mtime time.Time
}

func (v *vault) Filewrite(r *sftp.Request) (io.WriterAt, error) { return v.create(r) }

// OpenFile is for apps that read and write the same open file.
func (v *vault) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) { return v.create(r) }

func (v *vault) create(r *sftp.Request) (*upload, error) {
	fl := r.Pflags()
	return v.begin(r.Filepath, fl.Creat, fl.Trunc, fl.Excl)
}

func (v *vault) begin(name string, creat, trunc, excl bool) (*upload, error) {
	if v.blocked() {
		return nil, errStopped
	}
	abs, err := files.Resolve(v.root, name)
	if err != nil {
		return nil, plain(err)
	}
	fi, err := os.Stat(abs)
	exists := err == nil
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, plain(err)
	case exists && !fi.Mode().IsRegular():
		return nil, errors.New("not a file")
	case exists && excl && creat:
		return nil, fs.ErrExist
	case !exists && !creat:
		return nil, fs.ErrNotExist
	}
	if !exists {
		if err := v.parentOK(abs); err != nil {
			return nil, err
		}
	}
	u := v.user.Load()
	up := &upload{v: v, name: name, left: -1, dirty: !exists || trunc}
	if u.QuotaBytes > 0 {
		used, err := v.s.Files.Usage(u.ID)
		if err != nil {
			return nil, errors.New("storage error")
		}
		if up.left = u.QuotaBytes - used; up.left < 0 {
			return nil, files.ErrQuota
		}
	}
	if up.f, err = os.CreateTemp(v.s.Files.TmpDir(), "sftp-*"); err != nil {
		return nil, plain(err)
	}
	if exists && !trunc { // the app changes only a part of it
		err := func() error {
			if up.left >= 0 && fi.Size() > up.left {
				return files.ErrQuota
			}
			old, err := os.Open(abs)
			if err != nil {
				return err
			}
			defer old.Close()
			up.size, err = io.Copy(up.f, old)
			return err
		}()
		if err != nil {
			up.f.Close()
			os.Remove(up.f.Name())
			return nil, plain(err)
		}
	}
	v.mu.Lock()
	v.open[name] = up
	v.mu.Unlock()
	return up, nil
}

// parentOK reports an error unless the folder that will hold abs is there.
func (v *vault) parentOK(abs string) error {
	fi, err := os.Stat(filepath.Dir(abs))
	if err != nil {
		return plain(err)
	}
	if !fi.IsDir() {
		return fs.ErrNotExist
	}
	return nil
}

func (u *upload) ReadAt(p []byte, off int64) (int, error) { return u.f.ReadAt(p, off) }

// grow makes room up to end. u.mu is held.
func (u *upload) grow(end int64) error {
	if end < 0 {
		return errors.New("bad offset")
	}
	if u.left >= 0 && end > u.left {
		u.err = files.ErrQuota
		return u.err
	}
	u.dirty = true
	return nil
}

func (u *upload) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("bad offset")
	}
	end := off + int64(len(p))
	u.mu.Lock()
	err := u.grow(end)
	u.mu.Unlock()
	if err != nil {
		return 0, err
	}
	n, err := u.f.WriteAt(p, off)
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		u.err = plain(err)
		return n, u.err
	}
	u.size = max(u.size, end)
	return n, nil
}

func (u *upload) truncate(size int64) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.grow(size); err != nil {
		return err
	}
	if err := u.f.Truncate(size); err != nil {
		u.err = plain(err)
		return u.err
	}
	u.size = size
	return nil
}

// TransferError is called when the connection ends with the file open.
func (u *upload) TransferError(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.err == nil {
		u.err = err
	}
}

func (u *upload) Close() error {
	v := u.v
	u.mu.Lock()
	defer u.mu.Unlock()
	defer func() {
		v.mu.Lock()
		if v.open[u.name] == u {
			delete(v.open, u.name)
		}
		v.mu.Unlock()
	}()
	tmp := u.f.Name()
	defer os.Remove(tmp) // gone from there when it was placed
	err := u.f.Close()
	if u.err != nil {
		return u.err
	}
	if err != nil {
		return plain(err)
	}
	if v.blocked() {
		return errStopped
	}
	abs, err := files.Resolve(v.root, u.name)
	if err != nil {
		return plain(err)
	}
	if !u.dirty { // opened to write, but nothing was
		if !u.mtime.IsZero() {
			return plain(os.Chtimes(abs, time.Time{}, u.mtime))
		}
		return nil
	}
	usr := v.user.Load()
	// others may have filled the space since this one was opened
	if err := v.s.Files.CheckQuota(usr.ID, usr.QuotaBytes, u.size); err != nil {
		return err
	}
	os.Chmod(tmp, 0o640)
	if !u.mtime.IsZero() {
		os.Chtimes(tmp, time.Time{}, u.mtime)
	}
	old, serr := os.Stat(abs)
	if err := v.s.Files.Place(usr.ID, v.root, u.name, tmp, true); err != nil {
		log.Printf("sftp: write %s: %v", u.name, err)
		return plain(err)
	}
	if serr == nil && old.Size() > 0 {
		v.destructive()
	}
	if v.s.Written != nil {
		v.s.Written(usr.ID, u.name, abs)
	}
	v.act("upload", u.name, "", u.size)
	return nil
}

// ---------- changes ----------

func (v *vault) Filecmd(r *sftp.Request) error {
	if v.blocked() {
		return errStopped
	}
	abs, err := files.Resolve(v.root, r.Filepath)
	if err != nil {
		return plain(err)
	}
	if r.Method == "Setstat" {
		return v.setstat(r, abs)
	}
	if r.Filepath == "/" {
		return sftp.ErrSSHFxPermissionDenied
	}
	switch r.Method {
	case "Mkdir":
		if err := v.parentOK(abs); err != nil {
			return err
		}
		if err := os.Mkdir(abs, 0o750); err != nil {
			return plain(err)
		}
		v.act("mkdir", r.Filepath, "", 0)
		return nil
	case "Remove":
		return v.remove(r.Filepath, abs)
	case "Rmdir":
		return v.rmdir(r.Filepath, abs)
	case "Rename":
		return v.rename(r.Filepath, r.Target, false)
	}
	return sftp.ErrSSHFxOpUnsupported // links
}

// PosixRename is a rename that may replace a file.
func (v *vault) PosixRename(r *sftp.Request) error {
	if v.blocked() {
		return errStopped
	}
	return v.rename(r.Filepath, r.Target, true)
}

// setstat keeps the date and size an app sets; owners and permissions mean
// nothing here and are accepted, as apps give up on an error.
func (v *vault) setstat(r *sftp.Request, abs string) error {
	fl, st := r.AttrFlags(), r.Attributes()
	mtime := time.Unix(int64(st.Mtime), 0)
	up := v.uploading(r.Filepath)
	if up == nil {
		if _, err := os.Stat(abs); err != nil {
			return plain(err)
		}
	}
	if fl.Size {
		if up != nil {
			if err := up.truncate(int64(st.Size)); err != nil {
				return err
			}
		} else {
			t, err := v.begin(r.Filepath, false, false, false)
			if err != nil {
				return err
			}
			t.truncate(int64(st.Size)) // Close returns the error
			if err := t.Close(); err != nil {
				return err
			}
		}
	}
	if fl.Acmodtime {
		if up != nil {
			up.mu.Lock()
			up.mtime = mtime
			up.mu.Unlock()
			return nil
		}
		return plain(os.Chtimes(abs, time.Time{}, mtime))
	}
	return nil
}

func (v *vault) remove(rel, abs string) error {
	fi, err := os.Lstat(abs)
	if err != nil {
		return plain(err)
	}
	if fi.IsDir() {
		return errors.New("is a folder")
	}
	id := v.user.Load().ID
	if junk(path.Base(rel)) {
		err = os.Remove(abs)
		v.s.Files.InvalidateUsage(id)
	} else {
		_, err = v.s.Trash.Move(id, v.root, rel)
	}
	if err != nil {
		return plain(err)
	}
	v.destructive()
	v.act("trash", rel, "", 0)
	return nil
}

// rmdir deletes an empty folder. Apps empty a folder first, file by file.
func (v *vault) rmdir(rel, abs string) error {
	fi, err := os.Lstat(abs)
	if err != nil {
		return plain(err)
	}
	if !fi.IsDir() {
		return errors.New("not a folder")
	}
	if err := os.Remove(abs); err != nil {
		return plain(err)
	}
	if v.s.Styles != nil {
		v.s.Styles.Delete(v.user.Load().ID, rel)
	}
	v.act("delete", rel, "", 0)
	return nil
}

func (v *vault) rename(from, to string, replace bool) error {
	a, err := files.Resolve(v.root, from)
	if err != nil {
		return plain(err)
	}
	b, err := files.Resolve(v.root, to)
	if err != nil {
		return plain(err)
	}
	if from == "/" || to == "/" {
		return sftp.ErrSSHFxPermissionDenied
	}
	src, err := os.Lstat(a)
	if err != nil {
		return plain(err)
	}
	if a == b {
		return nil
	}
	if err := v.parentOK(b); err != nil {
		return err
	}
	id := v.user.Load().ID
	destructive := path.Ext(from) != "" && path.Ext(from) != path.Ext(to)
	if dst, err := os.Lstat(b); err == nil {
		if !replace || !src.Mode().IsRegular() || !dst.Mode().IsRegular() {
			return fs.ErrExist
		}
		destructive = true
		if v.s.Versions.Retention(id).Mode == files.ModeOff { // else Place keeps a version
			if _, err := v.s.Trash.Move(id, v.root, to); err != nil {
				return plain(err)
			}
		}
		err = v.s.Files.Place(id, v.root, to, a, true)
		if err != nil {
			return plain(err)
		}
	} else if err := v.s.Files.Move(v.root, from, to); err != nil {
		return plain(err)
	}
	if destructive {
		v.destructive()
	}
	// colours, versions and shares follow
	if v.s.Styles != nil {
		v.s.Styles.Move(id, from, to)
	}
	v.s.Versions.Move(id, from, to)
	if v.s.Moved != nil {
		v.s.Moved(id, from, to)
	}
	if path.Dir(from) == path.Dir(to) {
		v.act("rename", from, to, 0)
	} else {
		v.act("move", from, to, 0)
	}
	return nil
}

// junk files that computers scatter around are deleted outright.
func junk(name string) bool {
	return strings.HasPrefix(name, "._") || strings.HasPrefix(name, "~$") || name == ".DS_Store" ||
		strings.EqualFold(name, "Thumbs.db") || strings.EqualFold(name, "desktop.ini")
}
