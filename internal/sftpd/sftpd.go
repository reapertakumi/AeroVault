// Package sftpd serves each user's files over SFTP, for apps that do not
// speak WebDAV (such as Samsung's My Files). There is no shell and no port
// forwarding, only files.
package sftpd

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/guard"
)

const (
	maxConns     = 64
	maxSessions  = 10 // per connection
	loginTimeout = 30 * time.Second
)

// Client is the device at the other end.
type Client struct {
	IP     string
	Agent  string // "SFTP " and what the app calls itself
	Device string
}

type Server struct {
	Store    *auth.Store
	Files    *files.Service
	Trash    *files.Trash
	Styles   *files.Styles
	Versions *files.Versions
	Limiter  *auth.Limiter
	Guard    *guard.Guard
	KeyDir   string // holds the host keys, made on first start

	// Written, if set, is told about each file written.
	Written func(userID int64, rel, abs string)
	// Activity, if set, is told about each change (for the activity log).
	Activity func(userID int64, c Client, action, path, to string, size int64)
	// Moved, if set, is told about each item moved or renamed.
	Moved func(userID int64, from, to string)

	Recheck time.Duration // how often a login is checked again; 0 is a minute
}

// Serve takes connections on ln until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	keys, err := hostKeys(s.KeyDir)
	if err != nil {
		ln.Close()
		return err
	}
	for _, k := range keys {
		log.Printf("sftp: host key %s %s", k.PublicKey().Type(), ssh.FingerprintSHA256(k.PublicKey()))
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	context.AfterFunc(ctx, func() { ln.Close() })
	slots := make(chan struct{}, maxConns)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			time.Sleep(100 * time.Millisecond) // such as too many open files
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			s.conn(c, keys)
		}()
	}
}

func (s *Server) conn(c net.Conn, keys []ssh.Signer) {
	defer c.Close()
	ip, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		ip = c.RemoteAddr().String()
	}
	var user *auth.User
	var password string
	var tried [][32]byte // wrong ones on this connection
	login := func(m ssh.ConnMetadata, pass string) (*ssh.Permissions, error) {
		// Apps often try the same password in two ways; that is one try.
		sum := sha256.Sum256([]byte(m.User() + "\x00" + pass))
		for _, t := range tried {
			if subtle.ConstantTimeCompare(t[:], sum[:]) == 1 {
				return nil, auth.ErrInvalidLogin
			}
		}
		// Like WebDAV: an app password works during a lockout, but does not lift it.
		allowed, _ := s.Limiter.Allowed(ip)
		if !allowed && !s.Store.IsAppPassword(m.User(), pass, ip) {
			return nil, errors.New("too many failed logins, try later")
		}
		u, err := s.Store.AuthenticateApp(m.User(), pass, auth.Client{IP: ip, UserAgent: agent(m)}, "sftp")
		if err != nil {
			s.Limiter.Fail(ip)
			tried = append(tried, sum)
			return nil, err
		}
		if allowed {
			s.Limiter.Success(ip)
		}
		user, password = u, pass
		return nil, nil
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-AeroVault",
		MaxAuthTries:  6,
		PasswordCallback: func(m ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			return login(m, string(pass))
		},
		KeyboardInteractiveCallback: func(m ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			a, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(a) != 1 {
				return nil, auth.ErrInvalidLogin
			}
			return login(m, a[0])
		},
	}
	for _, k := range keys {
		cfg.AddHostKey(k)
	}
	c.SetDeadline(time.Now().Add(loginTimeout))
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	c.SetDeadline(time.Time{})
	go ssh.DiscardRequests(reqs)

	root, err := s.Files.UserRoot(user.ID)
	if err != nil {
		log.Printf("sftp: %v", err)
		return
	}
	v := &vault{s: s, root: root, open: map[string]*upload{},
		client: Client{IP: ip, Agent: agent(sc), Device: "SFTP · " + deviceName(sc)}}
	v.user.Store(user)

	// WebDAV checks the password on every request. A connection here can stay
	// open for days, so check now and then that it is still good.
	done := make(chan struct{})
	defer close(done)
	go func() {
		every := s.Recheck
		if every == 0 {
			every = time.Minute
		}
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			u, err := s.Store.AuthenticateApp(sc.User(), password, auth.Client{IP: ip}, "")
			if errors.Is(err, auth.ErrInvalidLogin) || (err == nil && u.ID != user.ID) {
				c.Close()
				return
			}
			if err == nil {
				v.user.Store(u) // the quota may have changed
			}
		}
	}()

	var sessions atomic.Int32
	var wg sync.WaitGroup
	defer wg.Wait()
	for nc := range chans {
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "only sftp")
			continue
		}
		if sessions.Load() >= maxSessions {
			nc.Reject(ssh.ResourceShortage, "too many sessions")
			continue
		}
		ch, reqs, err := nc.Accept()
		if err != nil {
			continue
		}
		sessions.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer sessions.Add(-1)
			session(ch, reqs, v)
		}()
	}
}

func session(ch ssh.Channel, reqs <-chan *ssh.Request, v *vault) {
	defer ch.Close()
	for r := range reqs {
		var sub struct{ Name string }
		if r.Type != "subsystem" || ssh.Unmarshal(r.Payload, &sub) != nil || sub.Name != "sftp" {
			if r.WantReply {
				r.Reply(false, nil)
			}
			continue
		}
		if r.WantReply {
			r.Reply(true, nil)
		}
		go ssh.DiscardRequests(reqs)
		srv := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: v, FilePut: v, FileCmd: v, FileList: v})
		err := srv.Serve()
		srv.Close()
		if err == nil || errors.Is(err, io.EOF) {
			ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		}
		return
	}
}

func agent(m ssh.ConnMetadata) string { return "SFTP " + string(m.ClientVersion()) }

func deviceName(m ssh.ConnMetadata) string {
	v := string(m.ClientVersion())
	if len(v) > len("SSH-2.0-") && v[:4] == "SSH-" {
		v = v[len("SSH-2.0-"):]
	}
	return auth.DeviceName(v)
}

// hostKeys loads the keys that identify this server, and makes the missing
// ones. Apps remember them, so they must stay the same. Older phone apps only
// know RSA or ECDSA.
func hostKeys(dir string) ([]ssh.Signer, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var out []ssh.Signer
	for _, k := range []struct {
		name string
		make func() (any, error)
	}{
		{"host_ed25519.pem", func() (any, error) { _, k, err := ed25519.GenerateKey(rand.Reader); return k, err }},
		{"host_ecdsa.pem", func() (any, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) }},
		{"host_rsa.pem", func() (any, error) { return rsa.GenerateKey(rand.Reader, 3072) }},
	} {
		p := filepath.Join(dir, k.name)
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			key, err := k.make()
			if err != nil {
				return nil, err
			}
			der, err := x509.MarshalPKCS8PrivateKey(key)
			if err != nil {
				return nil, err
			}
			b = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
			// a power cut must not leave half a key
			if err := os.WriteFile(p+".new", b, 0o600); err != nil {
				return nil, err
			}
			if err := os.Rename(p+".new", p); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		sg, err := ssh.ParsePrivateKey(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w (delete it to make a new one)", p, err)
		}
		out = append(out, sg)
	}
	return out, nil
}
