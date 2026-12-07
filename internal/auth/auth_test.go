package auth

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/db"
)

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := VerifyPassword("correct horse", h); !ok {
		t.Fatal("valid password rejected")
	}
	if ok, _ := VerifyPassword("wrong", h); ok {
		t.Fatal("wrong password accepted")
	}
}

func TestStoreSessions(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := NewStore(d)
	u, err := s.CreateUser("alice", "password1", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser("ALICE", "password1", false, 0); err != ErrUserExists {
		t.Fatalf("duplicate (case-insensitive) user: %v", err)
	}
	if _, err := s.Authenticate("alice", "nope"); err != ErrInvalidLogin {
		t.Fatal("bad password accepted")
	}
	if _, err := s.Authenticate("bob", "password1"); err != ErrInvalidLogin {
		t.Fatal("unknown user accepted")
	}
	tok, err := s.CreateSession(u.ID, Client{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionUser(tok, Client{}); err != nil || got.ID != u.ID {
		t.Fatalf("session lookup: %v", err)
	}
	if err := s.SetPassword(u.ID, "password2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionUser(tok, Client{}); err == nil {
		t.Fatal("session survived password change")
	}
	if _, err := s.AuthenticateBasic("alice", "password2", Client{}); err != nil {
		t.Fatal(err)
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter()
	for i := 0; i < 4; i++ {
		l.Fail("ip")
	}
	if ok, _ := l.Allowed("ip"); !ok {
		t.Fatal("locked too early")
	}
	l.Fail("ip")
	if ok, _ := l.Allowed("ip"); ok {
		t.Fatal("not locked after 5 failures")
	}
	l.Success("ip")
	if ok, _ := l.Allowed("ip"); !ok {
		t.Fatal("not unlocked after success")
	}
}

func TestTOTPVectors(t *testing.T) {
	// RFC 6238 appendix B (SHA-1), last 6 digits
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for ts, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		if got := TOTP(secret, time.Unix(ts, 0)); got != want {
			t.Errorf("TOTP at %d = %s, want %s", ts, got, want)
		}
	}
	now := time.Unix(1234567890, 0)
	if matchTOTP(secret, "005 924", now) < 0 || matchTOTP(secret, TOTP(secret, now.Add(-30*time.Second)), now) < 0 {
		t.Error("code with a space or one step old refused")
	}
	if matchTOTP(secret, TOTP(secret, now.Add(-90*time.Second)), now) >= 0 || matchTOTP(secret, "12345a", now) >= 0 {
		t.Error("old or malformed code accepted")
	}
}
