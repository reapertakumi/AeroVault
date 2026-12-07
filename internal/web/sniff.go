package web

import (
	"bufio"
	"errors"
	"html"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sniffListener lets the HTTPS port also answer plain http://: every TLS
// connection starts with a handshake record (first byte 0x16); anything
// else is someone who typed http://host:9999, and gets a redirect to
// https:// on the same port instead of Go's "Client sent an HTTP request
// to an HTTPS server".
type sniffListener struct {
	net.Listener
	conns  chan net.Conn
	done   chan struct{}
	once   sync.Once
	errMu  sync.Mutex
	err    error
	sniffs chan struct{} // limits connections being sniffed at once
}

func newSniffListener(l net.Listener) *sniffListener {
	s := &sniffListener{Listener: l, conns: make(chan net.Conn), done: make(chan struct{}), sniffs: make(chan struct{}, 256)}
	go s.loop()
	return s
}

func (s *sniffListener) loop() {
	for {
		c, err := s.Listener.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			s.errMu.Lock()
			s.err = err
			s.errMu.Unlock()
			s.Close()
			return
		}
		select {
		case s.sniffs <- struct{}{}:
		case <-s.done:
			c.Close()
			return
		}
		go func() {
			defer func() { <-s.sniffs }()
			s.sniff(c)
		}()
	}
}

func (s *sniffListener) sniff(c net.Conn) {
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c)
	b, err := br.Peek(1)
	if err != nil {
		c.Close()
		return
	}
	c.SetReadDeadline(time.Time{})
	pc := &peekedConn{Conn: c, r: br}
	if b[0] == 0x16 {
		select {
		case s.conns <- pc:
		case <-s.done:
			c.Close()
		}
		return
	}
	redirectPlain(pc, br)
}

// redirectPlain answers one plain-HTTP request with a redirect to https://.
func redirectPlain(c net.Conn, br *bufio.Reader) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	req, err := http.ReadRequest(br)
	if err != nil || req.Host == "" || strings.ContainsAny(req.Host, " \r\n/") {
		c.Write([]byte("HTTP/1.1 400 Bad Request\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"))
		return
	}
	code := "301 Moved Permanently"
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		code = "308 Permanent Redirect"
	}
	target := "https://" + req.Host + req.URL.RequestURI()
	esc := html.EscapeString(target)
	body := `<a href="` + esc + `">This port uses HTTPS: ` + esc + "</a>\n"
	c.Write([]byte("HTTP/1.1 " + code + "\r\nLocation: " + target + "\r\nContent-Type: text/html; charset=utf-8\r\nConnection: close\r\nContent-Length: " +
		strconv.Itoa(len(body)) + "\r\n\r\n" + body))
}

func (s *sniffListener) Accept() (net.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-s.done:
		s.errMu.Lock()
		defer s.errMu.Unlock()
		if s.err != nil {
			return nil, s.err
		}
		return nil, net.ErrClosed
	}
}

func (s *sniffListener) Close() error {
	var err error
	s.once.Do(func() {
		close(s.done)
		err = s.Listener.Close()
	})
	return err
}

type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (p *peekedConn) Read(b []byte) (int, error) { return p.r.Read(b) }
