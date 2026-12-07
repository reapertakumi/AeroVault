package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// certFiles returns the certificate and key AeroVault serves HTTPS with:
// AV_TLS_CERT/AV_TLS_KEY if set, otherwise a self-signed pair in
// DataDir/tls, made on first start and remade when AV_TLS_HOSTS gains a name
// the old one does not cover, or when it is close to expiring.
func (s *Server) certFiles() (certFile, keyFile string, selfSigned bool, err error) {
	if s.Cfg.TLSCert != "" {
		return s.Cfg.TLSCert, s.Cfg.TLSKey, false, nil
	}
	dir := filepath.Join(s.Cfg.DataDir, "tls")
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if !certCovers(certFile, s.Cfg.TLSHosts) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", "", true, err
		}
		if err := makeSelfSigned(certFile, keyFile, s.Cfg.TLSHosts); err != nil {
			return "", "", true, err
		}
		log.Printf("made a self-signed HTTPS certificate in %s for %v (delete the folder to make a new one)", dir, certNames(s.Cfg.TLSHosts))
	}
	return certFile, keyFile, true, nil
}

// certCovers reports whether the certificate at path exists, is valid for at
// least 30 more days and names every host in hosts.
func certCovers(path string, hosts []string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return false
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil || time.Until(c.NotAfter) < 30*24*time.Hour {
		return false
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			if !slices.ContainsFunc(c.IPAddresses, ip.Equal) {
				return false
			}
		} else if !slices.Contains(c.DNSNames, h) {
			return false
		}
	}
	return true
}

func certNames(hosts []string) []string {
	names := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" && h != "localhost" {
		names = append(names, h)
	}
	return append(names, hosts...)
}

func makeSelfSigned(certFile, keyFile string, hosts []string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return err
	}
	tpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "AeroVault", Organization: []string{"AeroVault"}},
		NotBefore:    time.Now().Add(-time.Hour),
		// Apple and browsers reject server certificates valid for over 825 days.
		NotAfter:              time.Now().AddDate(2, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	for _, h := range certNames(hosts) {
		if ip := net.ParseIP(h); ip != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, ip)
		} else {
			tpl.DNSNames = append(tpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tpl, &tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

// handleCert lets people download the self-signed certificate, so they can
// trust it on their devices (Windows needs that to map the WebDAV drive).
func (s *Server) handleCert(w http.ResponseWriter, r *http.Request) {
	if s.certPath == "" {
		jsonErr(w, http.StatusNotFound, "HTTPS is off")
		return
	}
	b, err := os.ReadFile(s.certPath)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "no certificate")
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", "aerovault.crt"))
	w.Write(b)
}

// redirectHTTPS sends plain-HTTP visitors to the HTTPS port; the health
// check keeps working over HTTP.
func (s *Server) redirectHTTPS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /healthz keeps working over HTTP; a proxy (Tailscale, Cloudflare,
		// Caddy) already did HTTPS for the visitor.
		if r.URL.Path == "/healthz" || s.viaProxy(r) {
			next.ServeHTTP(w, r)
			return
		}
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		target := "https://" + net.JoinHostPort(host, s.Cfg.HTTPSPublicPort) + r.URL.RequestURI()
		code := http.StatusMovedPermanently
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			code = http.StatusPermanentRedirect // keep the method and body
		}
		http.Redirect(w, r, target, code)
	})
}

func loadTLS(certFile, keyFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, errors.New("HTTPS certificate: " + err.Error())
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
}
