package web

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPSPortRedirectsPlainHTTP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "secure hello") }))
	ts.Listener = newSniffListener(ln)
	ts.StartTLS()
	defer ts.Close()
	addr := ln.Addr().String()

	// https:// works as before
	r, err := ts.Client().Get("https://" + addr + "/x")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	if string(b) != "secure hello" {
		t.Fatalf("https: %q", b)
	}

	// http:// on the same port is sent to https://
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err = c.Get("http://" + addr + "/files/a?b=1")
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 301 || r.Header.Get("Location") != "https://"+addr+"/files/a?b=1" {
		t.Fatalf("plain: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	r, _ = c.Post("http://"+addr+"/api/x", "text/plain", strings.NewReader("hi"))
	if r.StatusCode != 308 {
		t.Fatalf("post: %d", r.StatusCode)
	}

	// garbage gets a 400, and the listener keeps working
	conn, _ := net.Dial("tcp", addr)
	conn.Write([]byte("hello there\r\n\r\n"))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	conn.Close()
	if !strings.Contains(line, "400") {
		t.Fatalf("garbage: %q", line)
	}
	tc, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("tls after garbage: %v", err)
	}
	tc.Close()
}
