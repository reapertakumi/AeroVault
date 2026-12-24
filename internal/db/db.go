// Package db opens the SQLite database and applies migrations.
// SQLite holds metadata only (users, sessions, backup log, trash index, folder
// colors, stars, file versions, 2-step login); file contents live on disk.
package db

import (
	"database/sql"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite"
)

var migrations = []string{
	// v1
	`CREATE TABLE users(
		id            INTEGER PRIMARY KEY,
		username      TEXT NOT NULL UNIQUE COLLATE NOCASE,
		password_hash TEXT NOT NULL,
		is_admin      INTEGER NOT NULL DEFAULT 0,
		quota_bytes   INTEGER NOT NULL DEFAULT 0,
		created_at    INTEGER NOT NULL
	);
	CREATE TABLE sessions(
		token_hash TEXT PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		expires_at INTEGER NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX sessions_user ON sessions(user_id);
	CREATE TABLE backups(
		id          INTEGER PRIMARY KEY,
		name        TEXT NOT NULL,
		started_at  INTEGER NOT NULL,
		finished_at INTEGER,
		status      TEXT NOT NULL,
		files       INTEGER NOT NULL DEFAULT 0,
		copied      INTEGER NOT NULL DEFAULT 0,
		linked      INTEGER NOT NULL DEFAULT 0,
		bytes       INTEGER NOT NULL DEFAULT 0,
		error       TEXT
	);`,
	// v2: trash, per-folder color/icon, per-user settings
	`ALTER TABLE users ADD COLUMN prefs TEXT NOT NULL DEFAULT '{}';
	CREATE TABLE trash(
		id         TEXT PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		orig_path  TEXT NOT NULL,
		name       TEXT NOT NULL,
		is_dir     INTEGER NOT NULL,
		size       INTEGER NOT NULL,
		deleted_at INTEGER NOT NULL
	);
	CREATE INDEX trash_user ON trash(user_id, deleted_at);
	CREATE TABLE folder_style(
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		path    TEXT NOT NULL,
		color   TEXT NOT NULL DEFAULT '',
		icon    TEXT NOT NULL DEFAULT '',
		PRIMARY KEY(user_id, path)
	);`,
	// v3: file versions and per-user retention (versioning modes after Syncthing)
	`CREATE TABLE retention(
		user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		mode       TEXT NOT NULL,
		keep       INTEGER NOT NULL,
		days       INTEGER NOT NULL,
		trash_days INTEGER NOT NULL
	);
	CREATE TABLE versions(
		id         TEXT PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		path       TEXT NOT NULL,
		size       INTEGER NOT NULL,
		mtime      INTEGER NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX versions_path ON versions(user_id, path, created_at);`,
	// v4: result of the restore check run on each backup
	`ALTER TABLE backups ADD COLUMN check_json TEXT;`,
	// v5: 2-step login, app passwords for WebDAV, starred files and folders
	`ALTER TABLE users ADD COLUMN totp_secret TEXT NOT NULL DEFAULT '';
	ALTER TABLE users ADD COLUMN totp_step INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE recovery_codes(
		user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		code_hash TEXT NOT NULL,
		PRIMARY KEY(user_id, code_hash)
	);
	CREATE TABLE app_passwords(
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		hash       TEXT NOT NULL UNIQUE,
		created_at INTEGER NOT NULL,
		last_used  INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX app_passwords_user ON app_passwords(user_id);
	ALTER TABLE folder_style ADD COLUMN starred INTEGER NOT NULL DEFAULT 0;`,
	// v6: devices and sessions: where each session is used from, and the sign-in history
	`ALTER TABLE sessions ADD COLUMN ip TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE app_passwords ADD COLUMN last_ip TEXT NOT NULL DEFAULT '';
	CREATE TABLE login_events(
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		at         INTEGER NOT NULL,
		ip         TEXT NOT NULL,
		user_agent TEXT NOT NULL,
		method     TEXT NOT NULL,
		ok         INTEGER NOT NULL,
		detail     TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX login_events_user ON login_events(user_id, id);`,
	// v7: text index for searching inside documents (trigram: any part of a word matches)
	`CREATE TABLE content_docs(
		id      INTEGER PRIMARY KEY,
		user_id INTEGER NOT NULL,
		path    TEXT NOT NULL,
		size    INTEGER NOT NULL,
		mtime   INTEGER NOT NULL,
		UNIQUE(user_id, path)
	);
	CREATE VIRTUAL TABLE content_fts USING fts5(text, tokenize='trigram', content='', contentless_delete=1);`,
	// v8: activity log
	`CREATE TABLE activity(
		id      INTEGER PRIMARY KEY,
		user_id INTEGER NOT NULL,
		at      INTEGER NOT NULL,
		action  TEXT NOT NULL,
		path    TEXT NOT NULL DEFAULT '',
		to_path TEXT NOT NULL DEFAULT '',
		size    INTEGER NOT NULL DEFAULT 0,
		device  TEXT NOT NULL DEFAULT '',
		ip      TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX activity_user ON activity(user_id, id);`,
	// v9: share links, file requests and folders shared with other users
	`CREATE TABLE shares(
		id            INTEGER PRIMARY KEY,
		token         TEXT NOT NULL UNIQUE,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		path          TEXT NOT NULL,
		is_dir        INTEGER NOT NULL,
		kind          TEXT NOT NULL,
		to_user       INTEGER REFERENCES users(id) ON DELETE CASCADE,
		can_write     INTEGER NOT NULL DEFAULT 0,
		password_hash TEXT NOT NULL DEFAULT '',
		expires_at    INTEGER NOT NULL DEFAULT 0,
		max_downloads INTEGER NOT NULL DEFAULT 0,
		downloads     INTEGER NOT NULL DEFAULT 0,
		views         INTEGER NOT NULL DEFAULT 0,
		uploads       INTEGER NOT NULL DEFAULT 0,
		note          TEXT NOT NULL DEFAULT '',
		created_at    INTEGER NOT NULL,
		last_access   INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX shares_user ON shares(user_id);
	CREATE INDEX shares_to ON shares(to_user);`,
	// v10: push alerts (ntfy) and the ransomware guard's blocks
	`CREATE TABLE alerts(
		user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		url     TEXT NOT NULL DEFAULT '',
		events  TEXT NOT NULL DEFAULT 'login,fail,guard,share',
		guard   INTEGER NOT NULL DEFAULT 1
	);`,
	// v11: passkeys (sign in with a fingerprint, face or security key)
	`CREATE TABLE passkeys(
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		cred_id    BLOB NOT NULL UNIQUE,
		data       TEXT NOT NULL,
		name       TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		last_used  INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX passkeys_user ON passkeys(user_id);`,
	// v12: encrypted off-site copy of the backups
	`CREATE TABLE offsite(
		id         INTEGER PRIMARY KEY CHECK (id = 1),
		enabled    INTEGER NOT NULL DEFAULT 0,
		endpoint   TEXT NOT NULL DEFAULT '',
		region     TEXT NOT NULL DEFAULT '',
		bucket     TEXT NOT NULL DEFAULT '',
		prefix     TEXT NOT NULL DEFAULT '',
		access_key TEXT NOT NULL DEFAULT '',
		secret_key TEXT NOT NULL DEFAULT '',
		passphrase TEXT NOT NULL DEFAULT '',
		last_at    INTEGER NOT NULL DEFAULT 0,
		last_ok    INTEGER NOT NULL DEFAULT 0,
		last_text  TEXT NOT NULL DEFAULT '',
		detail     TEXT NOT NULL DEFAULT ''
	);`,
	// v13: photo albums, and where photos were taken (from EXIF)
	`CREATE TABLE albums(
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		cover      TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);
	CREATE INDEX albums_user ON albums(user_id);
	CREATE TABLE album_items(
		album_id INTEGER NOT NULL REFERENCES albums(id) ON DELETE CASCADE,
		path     TEXT NOT NULL,
		added_at INTEGER NOT NULL,
		PRIMARY KEY(album_id, path)
	);
	CREATE TABLE photo_places(
		user_id INTEGER NOT NULL,
		path    TEXT NOT NULL,
		size    INTEGER NOT NULL,
		mtime   INTEGER NOT NULL,
		lat     REAL NOT NULL DEFAULT 0,
		lon     REAL NOT NULL DEFAULT 0,
		taken   INTEGER NOT NULL DEFAULT 0,
		has_gps INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(user_id, path)
	);`,
	// v14: the server's own name, logo and wallpaper; tags on files;
	// auto-sort rules (off until the user turns them on)
	`CREATE TABLE branding(
		id        INTEGER PRIMARY KEY CHECK (id = 1),
		name      TEXT NOT NULL DEFAULT '',
		logo      BLOB,
		logo_type TEXT NOT NULL DEFAULT '',
		wall      BLOB,
		wall_type TEXT NOT NULL DEFAULT '',
		updated   INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE tags(
		id      INTEGER PRIMARY KEY,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name    TEXT NOT NULL COLLATE NOCASE,
		color   TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, name)
	);
	CREATE TABLE file_tags(
		tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
		user_id INTEGER NOT NULL,
		path    TEXT NOT NULL,
		PRIMARY KEY(tag_id, path)
	);
	CREATE INDEX file_tags_path ON file_tags(user_id, path);
	CREATE TABLE sort_rules(
		id       INTEGER PRIMARY KEY,
		user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		folder   TEXT NOT NULL,
		exts     TEXT NOT NULL DEFAULT '',
		contains TEXT NOT NULL DEFAULT '',
		dest     TEXT NOT NULL,
		enabled  INTEGER NOT NULL DEFAULT 1,
		moved    INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX sort_rules_user ON sort_rules(user_id);
	CREATE TABLE sort_settings(
		user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		enabled INTEGER NOT NULL DEFAULT 0
	);`,
	// v15: a deleted user's id is never given to a new user, who would get
	// the old one's activity, tags and kept files with it
	`CREATE TABLE user_ids(last INTEGER NOT NULL);
	INSERT INTO user_ids SELECT MAX(
		COALESCE((SELECT MAX(id) FROM users), 0), COALESCE((SELECT MAX(user_id) FROM activity), 0),
		COALESCE((SELECT MAX(user_id) FROM file_tags), 0), COALESCE((SELECT MAX(user_id) FROM photo_places), 0),
		COALESCE((SELECT MAX(user_id) FROM content_docs), 0));
	CREATE TRIGGER user_ids_used AFTER INSERT ON users BEGIN
		UPDATE user_ids SET last = MAX(last, NEW.id);
	END;
	CREATE TRIGGER users_gone AFTER DELETE ON users BEGIN
		DELETE FROM photo_places WHERE user_id = OLD.id;
		DELETE FROM file_tags WHERE user_id = OLD.id;
	END;`,
}

// Open opens (creating if needed) the database at path and migrates it.
func Open(path string) (*sql.DB, error) {
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "busy_timeout(5000)", "foreign_keys(1)", "synchronous(NORMAL)"} {
		q.Add("_pragma", p)
	}
	d, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(4)
	if err := migrate(d); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func migrate(d *sql.DB) error {
	var v int
	if err := d.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for i := v; i < len(migrations); i++ {
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
