package auth

import (
	"path/filepath"
	"testing"

	"github.com/reapertakumi/aerovault/internal/db"
)

func TestSessionsAndHistory(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	s := NewStore(d)
	u, _ := s.CreateUser("alice", "password1", true, 0)
	phone := Client{IP: "100.64.0.2", UserAgent: "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36 AeroVault-Android/1.0"}
	laptop := Client{IP: "192.168.1.20", UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0"}
	t1, _ := s.CreateSession(u.ID, phone)
	t2, _ := s.CreateSession(u.ID, laptop)
	list, err := s.ListSessions(u.ID, t2)
	if err != nil || len(list) != 2 {
		t.Fatalf("sessions: %v %v", list, err)
	}
	var phoneID int64
	for _, x := range list {
		switch x.Device {
		case "AeroVault app on Pixel 8":
			phoneID = x.ID
			if !x.App || x.Current {
				t.Errorf("phone: %+v", x)
			}
		case "Edge on Windows":
			if !x.Current || x.IP != "192.168.1.20" {
				t.Errorf("laptop: %+v", x)
			}
		default:
			t.Errorf("device name %q", x.Device)
		}
	}
	if err := s.EndSession(u.ID+1, phoneID); err == nil {
		t.Fatal("ended someone else's session")
	}
	if err := s.EndSession(u.ID, phoneID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionUser(t1, phone); err == nil {
		t.Fatal("ended session still works")
	}
	t3, _ := s.CreateSession(u.ID, phone)
	if n, _ := s.EndOtherSessions(u.ID, t2); n != 1 {
		t.Fatalf("ended %d others", n)
	}
	if _, err := s.SessionUser(t3, phone); err == nil {
		t.Fatal("other session survived")
	}
	if _, err := s.SessionUser(t2, laptop); err != nil {
		t.Fatal("this session was ended too")
	}

	s.RecordLogin(u.ID, laptop, "web", true, "")
	s.RecordLogin(u.ID, phone, "web", false, "wrong password")
	s.RecordLogin(u.ID, phone, "webdav", false, "wrong password")
	s.RecordLogin(u.ID, laptop, "web", true, "")
	if n := s.FailedSinceLastLogin(u.ID); n != 2 {
		t.Fatalf("failed since last login = %d, want 2", n)
	}
	for i := 0; i < historyKeep+20; i++ {
		s.RecordLogin(u.ID, laptop, "web", true, "")
	}
	h, _ := s.LoginHistory(u.ID, 1000)
	if len(h) != historyKeep {
		t.Fatalf("history keeps %d, want %d", len(h), historyKeep)
	}
	if _, err := s.AuthenticateBasic("alice", "nope", phone); err == nil {
		t.Fatal("bad webdav password accepted")
	}
	if h, _ := s.LoginHistory(u.ID, 1); h[0].Method != "webdav" || h[0].OK {
		t.Fatalf("webdav failure not recorded: %+v", h[0])
	}
}

func TestDeviceName(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1": "Safari on iPhone",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0":                                                    "Firefox on Mac",
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36":                         "Chrome on Android",
		"rclone/v1.68.2":                        "rclone",
		"Microsoft-WebDAV-MiniRedir/10.0.19045": "Windows Explorer",
		"":                                      "Unknown device",
	} {
		if got := DeviceName(ua); got != want {
			t.Errorf("%q: got %q, want %q", ua, got, want)
		}
	}
}
