package web

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/guard"
)

// startSFTP runs the SFTP server and returns its address.
func (h *harness) startSFTP() string {
	h.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		h.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := h.s.sftpServer()
	srv.Recheck = 50 * time.Millisecond
	go func() { srv.Serve(ctx, ln); close(done) }()
	h.t.Cleanup(func() { cancel(); <-done })
	return ln.Addr().String()
}

func dialSFTP(addr, user, pass string) (*ssh.Client, *sftp.Client, error) {
	c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(pass)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 10 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	s, err := sftp.NewClient(c)
	return c, s, err
}

func (h *harness) sftp(addr string) (*ssh.Client, *sftp.Client) {
	h.t.Helper()
	c, s, err := dialSFTP(addr, "alice", "alice-password")
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { c.Close() })
	return c, s
}

func sftpPut(t *testing.T, c *sftp.Client, name, body string) {
	t.Helper()
	f, err := c.Create(name)
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	if _, err := f.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", name, err)
	}
}

func sftpGet(t *testing.T, c *sftp.Client, name string) string {
	t.Helper()
	f, err := c.Open(name)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (h *harness) tmpFiles() int {
	des, _ := os.ReadDir(h.s.Files.TmpDir())
	n := 0
	for _, d := range des {
		if strings.HasPrefix(d.Name(), "sftp-") {
			n++
		}
	}
	return n
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

func TestSFTPFiles(t *testing.T) {
	h := newHarness(t)
	go h.s.Activity.Run(t.Context())
	_, c := h.sftp(h.startSFTP())

	if err := c.Mkdir("/Docs"); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("0123456789abcdef", 200_000) // 3.2 MB, many packets
	sftpPut(t, c, "/Docs/big.bin", big)
	if sftpGet(t, c, "/Docs/big.bin") != big {
		t.Fatal("big file differs")
	}
	sftpPut(t, c, "/Docs/a.txt", "one")
	sftpPut(t, c, "/Docs/a.txt", "two")
	if vs, _ := h.s.Versions.List(1, "/Docs/a.txt"); len(vs) != 1 {
		t.Fatalf("versions: %v", vs)
	}
	when := time.Unix(1_600_000_000, 0)
	if err := c.Chtimes("/Docs/a.txt", when, when); err != nil {
		t.Fatal(err)
	}
	if err := c.Chmod("/Docs/a.txt", 0o777); err != nil {
		t.Fatal(err)
	}
	fi, err := c.Stat("/Docs/a.txt")
	if err != nil || fi.Size() != 3 || !fi.ModTime().Equal(when) || fi.Mode().Perm() != 0o640 {
		t.Fatalf("stat: %v %v", fi, err)
	}
	if l, err := c.ReadDir("/Docs"); err != nil || len(l) != 2 {
		t.Fatalf("list: %v %v", l, err)
	}

	// changing part of a file keeps the rest, and the old copy
	f, err := c.OpenFile("/Docs/a.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteAt([]byte("W"), 1)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Truncate("/Docs/a.txt", 2); err != nil {
		t.Fatal(err)
	}
	if got := sftpGet(t, c, "/Docs/a.txt"); got != "tW" {
		t.Fatalf("got %q", got)
	}
	if vs, _ := h.s.Versions.List(1, "/Docs/a.txt"); len(vs) != 3 {
		t.Fatalf("versions: %v", vs)
	}

	// renames: plain ones never replace, posix ones keep a version
	if err := c.Rename("/Docs/a.txt", "/Docs/big.bin"); err == nil {
		t.Fatal("rename replaced a file")
	}
	if err := c.Rename("/Docs/a.txt", "/b.txt"); err != nil {
		t.Fatal(err)
	}
	if vs, _ := h.s.Versions.List(1, "/b.txt"); len(vs) != 3 {
		t.Fatal("versions did not follow")
	}
	sftpPut(t, c, "/new.txt", "new")
	if err := c.PosixRename("/new.txt", "/b.txt"); err != nil || sftpGet(t, c, "/b.txt") != "new" {
		t.Fatal("posix rename", err)
	}
	// with versions off, the replaced file goes to the trash
	if err := h.s.Versions.SetRetention(1, files.Retention{Mode: files.ModeOff, Keep: 5}); err != nil {
		t.Fatal(err)
	}
	sftpPut(t, c, "/new.txt", "newer")
	if err := c.PosixRename("/new.txt", "/b.txt"); err != nil || sftpGet(t, c, "/b.txt") != "newer" {
		t.Fatal("posix rename", err)
	}
	if l, _ := h.s.Trash.List(1); len(l) != 1 || l[0].OrigPath != "/b.txt" {
		t.Fatalf("trash: %v", l)
	}

	// deleting
	if err := c.RemoveDirectory("/Docs"); err == nil {
		t.Fatal("removed a folder with a file in it")
	}
	if err := c.Remove("/Docs/big.bin"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveDirectory("/Docs"); err != nil {
		t.Fatal(err)
	}
	if l, _ := h.s.Trash.List(1); len(l) != 2 {
		t.Fatalf("trash: %v", l)
	}
	if _, err := c.Stat("/Docs"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat: %v", err)
	}
	if h.tmpFiles() != 0 {
		t.Fatal("temporary files left")
	}
	eventually(t, "no activity from SFTP", func() bool {
		l, _ := h.s.Activity.List(activity.Query{UserID: 1, Limit: 50})
		return len(l) > 0 && strings.HasPrefix(l[0].Device, "SFTP")
	})
}

func TestSFTPStaysInside(t *testing.T) {
	h := newHarness(t)
	conn, c := h.sftp(h.startSFTP())
	if _, err := h.s.Store.CreateUser("bob", "bob-password", false, 0); err != nil {
		t.Fatal(err)
	}
	broot, _ := h.s.Files.UserRoot(2)
	os.WriteFile(filepath.Join(broot, "secret.txt"), []byte("bob"), 0o640)
	for _, p := range []string{"../2/secret.txt", "/../2/secret.txt", "/../../aerovault.db", "..\\2\\secret.txt"} {
		if f, err := c.Open(p); err == nil {
			f.Close()
			t.Fatalf("opened %s", p)
		} else if strings.Contains(err.Error(), h.data) {
			t.Fatalf("error tells the folder: %v", err)
		}
	}
	if err := c.Symlink("/etc/passwd", "/link"); err == nil {
		t.Fatal("made a symlink")
	}
	if err := c.Remove("/"); err == nil {
		t.Fatal("removed the top folder")
	}
	if err := c.Rename("/", "/x"); err == nil {
		t.Fatal("renamed the top folder")
	}
	// only files: no commands, no forwarding
	s, err := conn.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run("id"); err == nil {
		t.Fatal("ran a command")
	}
	if _, err := conn.Dial("tcp", strings.TrimPrefix(h.srv.URL, "http://")); err == nil {
		t.Fatal("forwarded a port")
	}
	if _, err := conn.Listen("tcp", "127.0.0.1:0"); err == nil {
		t.Fatal("forwarded a port back")
	}
}

func TestSFTPCutOffAndQuota(t *testing.T) {
	h := newHarness(t)
	addr := h.startSFTP()
	conn, c := h.sftp(addr)
	sftpPut(t, c, "/a.txt", "good")
	f, err := c.Create("/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("ha")); err != nil {
		t.Fatal(err)
	}
	if fi, err := c.Stat("/a.txt"); err != nil || fi.Size() != 2 || fi.Name() != "a.txt" {
		t.Fatalf("stat while sending: %v %v", fi, err)
	}
	conn.Close()
	eventually(t, "temporary file left", func() bool { return h.tmpFiles() == 0 })
	_, c = h.sftp(addr)
	if got := sftpGet(t, c, "/a.txt"); got != "good" {
		t.Fatalf("a cut-off upload replaced the file: %q", got)
	}

	if err := h.s.Store.UpdateUser(1, true, 1000); err != nil {
		t.Fatal(err)
	}
	_, c = h.sftp(addr)
	f, err = c.Create("/big")
	if err != nil {
		t.Fatal(err)
	}
	_, werr := f.Write(make([]byte, 5000))
	if cerr := f.Close(); werr == nil || cerr == nil {
		t.Fatalf("over the quota: %v %v", werr, cerr)
	}
	if _, err := c.Stat("/big"); err == nil {
		t.Fatal("file over the quota is there")
	}
	if h.tmpFiles() != 0 {
		t.Fatal("temporary files left")
	}
}

func TestSFTPLogin(t *testing.T) {
	h := newHarness(t)
	addr := h.startSFTP()

	// keyboard-interactive works too
	c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "alice", HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Auth: []ssh.AuthMethod{ssh.KeyboardInteractive(func(_, _ string, q []string, _ []bool) ([]string, error) {
			a := make([]string, len(q))
			for i := range a {
				a[i] = "alice-password"
			}
			return a, nil
		})}})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()

	// a changed password ends open connections
	conn, _ := h.sftp(addr)
	if err := h.s.Store.SetPassword(1, "another-password"); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() { conn.Wait(); close(gone) }()
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("still connected after the password changed")
	}

	for range 5 {
		if _, _, err := dialSFTP(addr, "alice", "wrong"); err == nil {
			t.Fatal("wrong password accepted")
		}
	}
	if _, _, err := dialSFTP(addr, "alice", "another-password"); err == nil {
		t.Fatal("not locked out after 5 wrong passwords")
	}
	n := 0
	l, _ := h.s.Store.LoginHistory(1, 50)
	for _, e := range l {
		if e.Method == "sftp" && !e.OK {
			n++
		}
	}
	if n != 5 {
		t.Fatalf("%d failed logins recorded, want 5", n)
	}
}

func TestSFTPGuard(t *testing.T) {
	h := newHarness(t)
	_, c := h.sftp(h.startSFTP())
	root, _ := h.s.Files.UserRoot(1)
	for i := range guard.Threshold + 1 {
		os.WriteFile(filepath.Join(root, "f"+string(rune('a'+i/26))+string(rune('a'+i%26))), []byte("x"), 0o640)
	}
	l, err := c.ReadDir("/")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, fi := range l {
		if err = c.Remove("/" + fi.Name()); err != nil {
			break
		}
		n++
	}
	if n != guard.Threshold || err == nil || !strings.Contains(err.Error(), "stopped this device") {
		t.Fatalf("after %d deletes: %v", n, err)
	}
	if _, err := c.Create("/x"); err == nil {
		t.Fatal("a stopped device can still write")
	}
	if _, err := c.ReadDir("/"); err != nil {
		t.Fatalf("a stopped device can still read: %v", err)
	}
}
