// AeroVault: a small self-hosted cloud for the Raspberry Pi.
//
//	aerovault serve                       run the server (default)
//	aerovault healthcheck                 exit 0 if the server answers /healthz
//	aerovault create-admin USER PASSWORD  create an admin account
//	aerovault reset-password USER PASSWORD
//	aerovault backup                      take a snapshot now
//	aerovault bench                       time thumbnail generation on this machine
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // TZ support in a scratch image

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/alerts"
	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/autosort"
	"github.com/reapertakumi/aerovault/internal/backup"
	"github.com/reapertakumi/aerovault/internal/branding"
	"github.com/reapertakumi/aerovault/internal/config"
	"github.com/reapertakumi/aerovault/internal/db"
	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/guard"
	"github.com/reapertakumi/aerovault/internal/health"
	"github.com/reapertakumi/aerovault/internal/offsite"
	"github.com/reapertakumi/aerovault/internal/photos"
	"github.com/reapertakumi/aerovault/internal/shares"
	"github.com/reapertakumi/aerovault/internal/tags"
	"github.com/reapertakumi/aerovault/internal/thumbs"
	"github.com/reapertakumi/aerovault/internal/update"
	"github.com/reapertakumi/aerovault/internal/video"
	"github.com/reapertakumi/aerovault/internal/web"
)

var version = "dev" // set at build time with -ldflags "-X main.version=..." (<branch or tag>-<commit>)

// release is the version people see, like 1.0.0 (or 1.0.0-3-gabc1234 for a
// build 3 commits after it); set with -ldflags "-X main.release=...".
var release = "dev"

func main() {
	log.SetFlags(log.LstdFlags)
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(release, version)
		return
	}
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "healthcheck":
		os.Exit(healthcheck(cfg))
	case "bench":
		dir := filepath.Join(cfg.DataDir, "tmp")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			log.Fatal(err)
		}
		log.SetOutput(io.Discard) // keep the table clean; errors still go to stderr below
		if err := thumbs.Bench(dir, os.Stdout); err != nil {
			log.SetOutput(os.Stderr)
			log.Fatal(err)
		}
		return
	case "serve", "create-admin", "reset-password", "backup", "offsite-restore":
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q (serve|healthcheck|create-admin|reset-password|backup|offsite-restore|bench)\n", cmd)
		os.Exit(2)
	}

	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		log.Fatal(err)
	}
	database, err := db.Open(filepath.Join(cfg.DataDir, "aerovault.db"))
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer database.Close()
	store := auth.NewStore(database)
	fsvc, err := files.New(cfg.DataDir)
	if err != nil {
		log.Fatalf("storage: %v", err)
	}
	bm := &backup.Manager{DB: database, FilesDir: fsvc.FilesDir(), BackupDir: cfg.BackupDir, Keep: cfg.BackupKeep}
	off := offsite.New(database, cfg.DataDir)
	bm.AfterRun = func(ctx context.Context, dir string) { off.Sync(ctx, dir) }

	switch cmd {
	case "create-admin", "reset-password":
		if len(os.Args) != 4 {
			log.Fatalf("usage: aerovault %s USER PASSWORD", cmd)
		}
		if cmd == "create-admin" {
			u, err := store.CreateUser(os.Args[2], os.Args[3], true, 0)
			if err != nil {
				log.Fatal(err)
			}
			fmt.Printf("created admin %q (id %d)\n", u.Username, u.ID)
		} else {
			var id int64
			if err := database.QueryRow(`SELECT id FROM users WHERE username=?`, os.Args[2]).Scan(&id); err != nil {
				log.Fatalf("user %q not found", os.Args[2])
			}
			if err := store.SetPassword(id, os.Args[3]); err != nil {
				log.Fatal(err)
			}
			fmt.Println("password updated")
		}
		return
	case "offsite-restore":
		// aerovault offsite-restore DIR: download and decrypt the off-site
		// copy into DIR (DIR/aerovault.db and DIR/files). The settings come
		// from this data folder's database, or from AV_OFFSITE_* variables
		// when the Pi it lived on is gone.
		if len(os.Args) != 3 {
			log.Fatal("usage: aerovault offsite-restore DIR")
		}
		c := off.Get()
		for k, p := range map[string]*string{"AV_OFFSITE_ENDPOINT": &c.Endpoint, "AV_OFFSITE_REGION": &c.Region, "AV_OFFSITE_BUCKET": &c.Bucket,
			"AV_OFFSITE_PREFIX": &c.Prefix, "AV_OFFSITE_ACCESS_KEY": &c.AccessKey, "AV_OFFSITE_SECRET_KEY": &c.SecretKey, "AV_OFFSITE_PASSPHRASE": &c.Passphrase} {
			if v := os.Getenv(k); v != "" {
				*p = v
			}
		}
		err := offsite.Restore(context.Background(), c, os.Args[2], func(rel string, done, total int) {
			if done%100 == 0 || done == total {
				fmt.Printf("%d/%d files\n", done, total)
			}
		})
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("restored into", os.Args[2], "- stop AeroVault, then put aerovault.db and files/ into the data folder")
		return
	case "backup":
		bm.AfterRun = nil // here it must be waited for
		name, err := bm.Run(context.Background())
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("snapshot", name)
		if off.Get().Enabled {
			if err := off.Sync(context.Background(), filepath.Join(cfg.BackupDir, name)); err != nil {
				log.Fatal("off-site copy: ", err)
			}
			fmt.Println("off-site copy up to date")
		}
		return
	}

	fsvc.CleanTmp()
	bm.Interrupted()
	if dirs, err := os.ReadDir(fsvc.FilesDir()); err == nil {
		for _, d := range dirs { // files kept from deleted users
			if id, err := strconv.ParseInt(d.Name(), 10, 64); err == nil {
				store.ReserveIDs(id)
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if cfg.BackupTime != "off" {
		hh, mm, _ := config.ParseHHMM(cfg.BackupTime)
		go bm.Schedule(ctx, hh, mm)
	}
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			store.PurgeExpiredSessions()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()

	tsvc, err := thumbs.New(filepath.Join(cfg.DataDir, "thumbs"), 96<<20) // fits one 50 MP photo
	if err != nil {
		log.Fatalf("thumbnails: %v", err)
	}
	styles := files.NewStyles(database)
	trash := files.NewTrash(database, fsvc, styles)
	versions := files.NewVersions(database, fsvc)
	vids := video.New(filepath.Join(cfg.DataDir, "playable"), fsvc.TmpDir())
	if !vids.OK() {
		log.Print("no ffmpeg found: videos can't be converted or edited")
	}
	go func() { // age out trash and old versions: at start, then hourly
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			trash.Purge(time.Now())
			versions.CleanAll(time.Now())
			vids.Clean(time.Now())
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	acts := activity.New(database)
	go acts.Run(ctx)
	srv := &web.Server{
		Cfg: cfg, Store: store, Files: fsvc, Thumbs: tsvc, Video: vids, Trash: trash, Styles: styles, Version: version, Release: release, Hashes: files.NewHashes(), Activity: acts,
		Shares: shares.New(database), Photos: photos.New(database), Tags: tags.New(database), Brand: branding.New(database), Rules: autosort.New(database), Offsite: off, Alerts: alerts.New(database), Guard: guard.New(database),
		Versions: versions, Dups: files.NewDuplicates(), Health: health.New("Files", cfg.DataDir, "Backups", cfg.BackupDir),
		Uploads: files.NewUploads(fsvc), Backups: bm, Limiter: auth.NewLimiter(),
		Updates: update.New(cfg.UpdateRepo, version, cfg.UpdateCheck),
	}
	go srv.Updates.Run(ctx)
	// users' file folders, for the background jobs below
	roots := func() map[int64]string {
		out := map[int64]string{}
		users, err := store.ListUsers()
		if err != nil {
			log.Printf("list users: %v", err)
		}
		for _, u := range users {
			if root, err := fsvc.UserRoot(u.ID); err == nil {
				out[u.ID] = root
			}
		}
		return out
	}
	// search index for looking inside documents: new files at once, the
	// rest in a sync pass a minute after start and then hourly
	fsvc.Index = files.NewIndex(database)
	go fsvc.Index.Run(ctx, roots, time.Minute, time.Hour)
	// thumbnails ahead of time: new uploads at once, older photos without
	// one in a single pass a few minutes after start
	go tsvc.RunWarmer(ctx, roots, 3*time.Minute)
	log.Printf("AeroVault %s, %s (data=%s, backups=%s, backup time=%s)", release, version, cfg.DataDir, cfg.BackupDir, cfg.BackupTime)
	if err := srv.Serve(ctx); err != nil {
		log.Fatal(err)
	}
	log.Print("bye")
}

func healthcheck(cfg config.Config) int {
	addr := cfg.Addr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
