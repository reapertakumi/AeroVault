package offsite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// s3 is a small client for S3-compatible storage (AWS S3, Backblaze B2,
// Cloudflare R2, Wasabi, MinIO...): put, get and delete objects, signed
// with AWS Signature V4. Bodies are not hashed (UNSIGNED-PAYLOAD): they are
// encrypted and authenticated by us anyway, and TLS protects the transfer.
type s3 struct {
	endpoint *url.URL // https://s3.us-west-004.backblazeb2.com
	region   string
	bucket   string
	prefix   string // "aerovault/" or ""
	access   string
	secret   string
	client   *http.Client
}

// A transfer may take as long as it needs, but not stand still.
var stallAfter = 5 * time.Minute

var errStalled = errors.New("the connection to the storage stalled")

var transport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout:   30 * time.Second,
	IdleConnTimeout:       90 * time.Second,
	ExpectContinueTimeout: time.Second,
	ForceAttemptHTTP2:     true,
}

// moving resets the stall timer whenever something was read through it.
type moving struct {
	io.Reader
	t     *time.Timer
	close func() error
}

func (m *moving) Read(p []byte) (int, error) {
	m.t.Reset(stallAfter)
	n, err := m.Reader.Read(p)
	if n > 0 {
		m.t.Reset(stallAfter)
	}
	return n, err
}

func (m *moving) Close() error { return m.close() }

var ErrNotFound = errors.New("not found")

func newS3(c Config) (*s3, error) {
	u, err := url.Parse(strings.TrimRight(c.Endpoint, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("the endpoint must look like https://s3.eu-central-003.backblazeb2.com")
	}
	if u.Scheme == "http" && !strings.HasPrefix(u.Hostname(), "127.") && u.Hostname() != "localhost" {
		return nil, errors.New("the endpoint must use https")
	}
	region := c.Region
	if region == "" {
		region = "us-east-1"
	}
	p := strings.Trim(c.Prefix, "/")
	if p != "" {
		p += "/"
	}
	return &s3{endpoint: u, region: region, bucket: c.Bucket, prefix: p, access: c.AccessKey, secret: c.SecretKey,
		client: &http.Client{Transport: transport}}, nil
}

func uriEncode(s string, slash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' || (slash && c == '/') {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func hmacSHA(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func (c *s3) request(ctx context.Context, method, key string, body io.Reader, size int64) (*http.Response, error) {
	path := "/" + uriEncode(c.bucket, false) + "/" + uriEncode(c.prefix+key, true)
	if key == "" {
		path = "/" + uriEncode(c.bucket, false) + "/"
	}
	u := *c.endpoint
	u.Path = strings.TrimRight(c.endpoint.Path, "/") + path
	u.RawPath = strings.TrimRight(c.endpoint.EscapedPath(), "/") + path
	u.RawQuery = ""
	if key == "" {
		u.RawQuery = "max-keys=1&prefix=" + uriEncode(c.prefix, false)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	stall := time.AfterFunc(stallAfter, func() { cancel(errStalled) })
	stop := func() { stall.Stop(); cancel(nil) }
	if body != nil {
		body = &moving{Reader: body, t: stall, close: func() error { return nil }}
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		stop()
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	day := now.Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", "UNSIGNED-PAYLOAD")
	canonQuery := ""
	if u.RawQuery != "" {
		// keys sorted: max-keys, prefix
		canonQuery = "max-keys=1&prefix=" + uriEncode(c.prefix, false)
	}
	signed := "host;x-amz-content-sha256;x-amz-date"
	canon := strings.Join([]string{method, u.EscapedPath(), canonQuery,
		"host:" + u.Host, "x-amz-content-sha256:UNSIGNED-PAYLOAD", "x-amz-date:" + amzDate, "",
		signed, "UNSIGNED-PAYLOAD"}, "\n")
	sum := sha256.Sum256([]byte(canon))
	scope := day + "/" + c.region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	k := hmacSHA([]byte("AWS4"+c.secret), day)
	k = hmacSHA(k, c.region)
	k = hmacSHA(k, "s3")
	k = hmacSHA(k, "aws4_request")
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.access+"/"+scope+", SignedHeaders="+signed+
		", Signature="+hex.EncodeToString(hmacSHA(k, toSign)))
	resp, err := c.client.Do(req)
	if err != nil {
		if errors.Is(context.Cause(ctx), errStalled) {
			err = errStalled
		}
		stop()
		return nil, err
	}
	in := resp.Body
	resp.Body = &moving{Reader: in, t: stall, close: func() error { stop(); return in.Close() }}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		msg := string(b)
		if i := strings.Index(msg, "<Message>"); i >= 0 {
			msg = msg[i+9:]
			if j := strings.Index(msg, "</Message>"); j >= 0 {
				msg = msg[:j]
			}
		}
		return nil, fmt.Errorf("%s %s: %s %s", method, key, resp.Status, strings.TrimSpace(msg))
	}
	return resp, nil
}

func (c *s3) put(ctx context.Context, key string, body io.Reader, size int64) error {
	resp, err := c.request(ctx, http.MethodPut, key, body, size)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

func (c *s3) get(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, err := c.request(ctx, http.MethodGet, key, nil, 0)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (c *s3) del(ctx context.Context, key string) error {
	resp, err := c.request(ctx, http.MethodDelete, key, nil, 0)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// list checks the bucket can be read (and the keys work).
func (c *s3) list(ctx context.Context) error {
	resp, err := c.request(ctx, http.MethodGet, "", nil, 0)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}
