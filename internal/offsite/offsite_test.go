package offsite

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reapertakumi/aerovault/internal/db"
)

func TestCryptRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	for _, n := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 7} {
		data := bytes.Repeat([]byte{byte(n)}, n)
		er, _ := newEncReader(key, "obj", bytes.NewReader(data), int64(n))
		var enc bytes.Buffer
		io.Copy(&enc, er)
		if int64(enc.Len()) != sealedSize(int64(n)) {
			t.Fatalf("%d: size %d, want %d", n, enc.Len(), sealedSize(int64(n)))
		}
		var out bytes.Buffer
		if _, err := decrypt(key, "obj", bytes.NewReader(enc.Bytes()), &out); err != nil || !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("%d: round trip: %v", n, err)
		}
		if n > chunkSize {
			cut := enc.Bytes()[:enc.Len()-chacha20Tail(n)]
			if _, err := decrypt(key, "obj", bytes.NewReader(cut), io.Discard); err == nil {
				t.Fatalf("%d: truncated copy decrypted", n)
			}
		}
		if _, err := decrypt(key, "other", bytes.NewReader(enc.Bytes()), io.Discard); err == nil {
			t.Fatalf("%d: swapped object decrypted", n)
		}
	}
}

// chacha20Tail is the size of the last sealed chunk.
func chacha20Tail(n int) int {
	r := n % chunkSize
	if r == 0 {
		r = chunkSize
	}
	return r + 16
}

// TestSyncAgainstS3 runs against a real S3 server when AV_TEST_S3 is set
// (endpoint,bucket,access,secret), e.g. "rclone serve s3".
func TestSyncAgainstS3(t *testing.T) {
	env := os.Getenv("AV_TEST_S3")
	if env == "" {
		t.Skip("AV_TEST_S3 not set")
	}
	p := strings.Split(env, ",")
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	s := New(database, dir)
	c := Config{Enabled: true, Endpoint: p[0], Bucket: p[1], AccessKey: p[2], SecretKey: p[3], Prefix: "av-test", Passphrase: "correct horse battery"}
	if err := s.Set(c); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Test(ctx); err != nil {
		t.Fatal("test:", err)
	}
	snap := filepath.Join(dir, "snap")
	write := func(rel, data string) {
		p := filepath.Join(snap, "files", rel)
		os.MkdirAll(filepath.Dir(p), 0o750)
		os.WriteFile(p, []byte(data), 0o640)
	}
	write("1/a.txt", "alpha")
	write("1/sub/b.txt", strings.Repeat("b", 200000))
	os.WriteFile(filepath.Join(snap, "aerovault.db"), []byte("db1"), 0o640)
	if err := s.Sync(ctx, snap); err != nil {
		t.Fatal("sync 1:", err)
	}
	if st := s.Status(); st.Uploaded != 200005 || !st.LastOK {
		t.Fatalf("status 1: %+v", st)
	}
	write("1/c.txt", "new")
	os.Remove(filepath.Join(snap, "files", "1/a.txt"))
	if err := s.Sync(ctx, snap); err != nil {
		t.Fatal("sync 2:", err)
	}
	if st := s.Status(); st.Uploaded != 3 {
		t.Fatalf("status 2: %+v", st)
	}
	out := filepath.Join(dir, "restore")
	if err := Restore(ctx, s.Get(), out, nil); err != nil {
		t.Fatal("restore:", err)
	}
	for rel, want := range map[string]string{"files/1/c.txt": "new", "files/1/sub/b.txt": strings.Repeat("b", 200000), "aerovault.db": "db1"} {
		b, err := os.ReadFile(filepath.Join(out, rel))
		if err != nil || string(b) != want {
			t.Fatalf("restored %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "files/1/a.txt")); err == nil {
		t.Fatal("deleted file came back")
	}
	bad := s.Get()
	bad.Passphrase = "wrong passphrase!!"
	if err := Restore(ctx, bad, filepath.Join(dir, "r2"), nil); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("wrong passphrase: %v", err)
	}
}
