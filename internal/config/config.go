// Package config loads AeroVault settings from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Addr         string // listen address, e.g. ":8080"
	DataDir      string // holds aerovault.db, files/, tmp/
	BackupDir    string // snapshot destination
	BackupTime   string // daily "HH:MM" local time, or "off"
	BackupKeep   int    // snapshots to keep
	SecureCookie bool   // force Secure flag on cookies
	TrustProxy   bool   // trust X-Forwarded-For / X-Forwarded-Proto
	MaxChunk     int64  // max bytes per upload chunk request

	// HTTPS next to HTTP. With no certificate given, a self-signed one is made
	// in DataDir/tls on first start.
	HTTPPublicPort  string   // port people reach plain HTTP on, if Docker maps it elsewhere
	HTTPSAddr       string   // e.g. ":9999", or "off"
	HTTPSPublicPort string   // port people reach HTTPS on, if Docker maps it elsewhere
	TLSCert         string   // your own certificate (PEM), optional
	TLSKey          string   // its key (PEM)
	TLSHosts        []string // extra names/IPs for the self-signed certificate
	HTTPSRedirect   bool     // send plain-HTTP visitors to HTTPS

	// SFTP, for apps without WebDAV such as Samsung's My Files.
	SFTPAddr       string // e.g. ":2022", or "off"
	SFTPPublicPort string // port people reach SFTP on, if Docker maps it elsewhere

	UpdateCheck bool   // ask GitHub twice a day whether a newer image is out
	UpdateRepo  string // owner/name of the repository images are built from
}

func Load() (Config, error) {
	c := Config{
		Addr:         env("AV_ADDR", ":8080"),
		DataDir:      env("AV_DATA_DIR", "/data"),
		BackupDir:    env("AV_BACKUP_DIR", "/backups"),
		BackupTime:   strings.ToLower(env("AV_BACKUP_TIME", "03:00")),
		BackupKeep:   envInt("AV_BACKUP_KEEP", 7),
		SecureCookie: envBool("AV_SECURE_COOKIE", false),
		TrustProxy:   envBool("AV_TRUST_PROXY", false),
		MaxChunk:     int64(envInt("AV_MAX_CHUNK_MB", 64)) << 20,

		HTTPSAddr:       strings.ToLower(env("AV_HTTPS_ADDR", ":9999")),
		HTTPPublicPort:  env("AV_HTTP_PORT", ""),
		HTTPSPublicPort: env("AV_HTTPS_PORT", ""),
		TLSCert:         env("AV_TLS_CERT", ""),
		TLSKey:          env("AV_TLS_KEY", ""),
		HTTPSRedirect:   envBool("AV_HTTPS_REDIRECT", false),

		SFTPAddr:       strings.ToLower(env("AV_SFTP_ADDR", "off")),
		SFTPPublicPort: env("AV_SFTP_PORT", ""),

		UpdateCheck: envBool("AV_UPDATE_CHECK", true),
		UpdateRepo:  env("AV_UPDATE_REPO", "reapertakumi/aerovault"),
	}
	for _, h := range strings.Split(env("AV_TLS_HOSTS", ""), ",") {
		if h = strings.TrimSpace(h); h != "" {
			c.TLSHosts = append(c.TLSHosts, h)
		}
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return c, fmt.Errorf("set both AV_TLS_CERT and AV_TLS_KEY, or neither")
	}
	if c.HTTPPublicPort == "" {
		if i := strings.LastIndex(c.Addr, ":"); i >= 0 {
			c.HTTPPublicPort = c.Addr[i+1:]
		}
	}
	if c.HTTPSPublicPort == "" && c.HTTPSAddr != "off" {
		if i := strings.LastIndex(c.HTTPSAddr, ":"); i >= 0 {
			c.HTTPSPublicPort = c.HTTPSAddr[i+1:]
		}
	}
	if c.SFTPPublicPort == "" && c.SFTPAddr != "off" {
		if i := strings.LastIndex(c.SFTPAddr, ":"); i >= 0 {
			c.SFTPPublicPort = c.SFTPAddr[i+1:]
		}
	}
	if c.BackupKeep < 1 {
		return c, fmt.Errorf("AV_BACKUP_KEEP must be >= 1")
	}
	if c.BackupTime != "off" {
		if _, _, err := ParseHHMM(c.BackupTime); err != nil {
			return c, fmt.Errorf("AV_BACKUP_TIME: %w", err)
		}
	}
	return c, nil
}

// ParseHHMM parses "03:00" into hour and minute.
func ParseHHMM(s string) (int, int, error) {
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		return 0, 0, fmt.Errorf("want HH:MM, got %q", s)
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, 0, fmt.Errorf("want HH:MM, got %q", s)
	}
	return hh, mm, nil
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	if v, err := strconv.ParseBool(os.Getenv(k)); err == nil {
		return v
	}
	return def
}
