package state

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db       *sql.DB
	stateDir string
}

type SessionLink struct {
	ID                int64
	ClaudeID          string
	AgyID             string
	Workspace         string
	Title             string
	ClaudeTurnsSynced int
	AgyTurnsSynced    int
	ClaudeLastUUID    string
	ClaudeMtime       int64
	AgyMtime          int64
	Engine            string
	UpdatedAt         int64
}

type FileSyncRecord struct {
	Kind        string
	Scope       string
	RelPath     string
	ClaudeHash  string
	AgyHash     string
	ClaudeMtime int64
	AgyMtime    int64
	SyncedAt    int64
}

func Open(stateDir string) (*Store, error) {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(stateDir, "state.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, stateDir: stateDir}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) StateDir() string {
	return s.stateDir
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS session_links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	claude_id TEXT NOT NULL UNIQUE,
	agy_id TEXT NOT NULL UNIQUE,
	workspace TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	claude_turns_synced INTEGER NOT NULL DEFAULT 0,
	agy_turns_synced INTEGER NOT NULL DEFAULT 0,
	claude_last_uuid TEXT NOT NULL DEFAULT '',
	claude_mtime INTEGER NOT NULL DEFAULT 0,
	agy_mtime INTEGER NOT NULL DEFAULT 0,
	engine TEXT NOT NULL DEFAULT 'native',
	updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS file_sync_state (
	kind TEXT NOT NULL,
	scope TEXT NOT NULL,
	rel_path TEXT NOT NULL,
	claude_hash TEXT NOT NULL DEFAULT '',
	agy_hash TEXT NOT NULL DEFAULT '',
	claude_mtime INTEGER NOT NULL DEFAULT 0,
	agy_mtime INTEGER NOT NULL DEFAULT 0,
	synced_at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (kind, scope, rel_path)
);
`
	_, err := s.db.Exec(schema)
	return err
}

func (s *Store) GetLinkByClaudeID(claudeID string) (*SessionLink, error) {
	return s.scanLink(s.db.QueryRow(`
		SELECT id, claude_id, agy_id, workspace, title, claude_turns_synced, agy_turns_synced,
		       claude_last_uuid, claude_mtime, agy_mtime, engine, updated_at
		FROM session_links WHERE claude_id = ?`, claudeID))
}

func (s *Store) GetLinkByAgyID(agyID string) (*SessionLink, error) {
	return s.scanLink(s.db.QueryRow(`
		SELECT id, claude_id, agy_id, workspace, title, claude_turns_synced, agy_turns_synced,
		       claude_last_uuid, claude_mtime, agy_mtime, engine, updated_at
		FROM session_links WHERE agy_id = ?`, agyID))
}

func (s *Store) ListLinks() ([]SessionLink, error) {
	rows, err := s.db.Query(`
		SELECT id, claude_id, agy_id, workspace, title, claude_turns_synced, agy_turns_synced,
		       claude_last_uuid, claude_mtime, agy_mtime, engine, updated_at
		FROM session_links ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionLink
	for rows.Next() {
		var l SessionLink
		if err := rows.Scan(&l.ID, &l.ClaudeID, &l.AgyID, &l.Workspace, &l.Title,
			&l.ClaudeTurnsSynced, &l.AgyTurnsSynced, &l.ClaudeLastUUID,
			&l.ClaudeMtime, &l.AgyMtime, &l.Engine, &l.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) UpsertLink(l SessionLink) error {
	if l.UpdatedAt == 0 {
		l.UpdatedAt = time.Now().Unix()
	}
	if l.Engine == "" {
		l.Engine = "native"
	}
	_, err := s.db.Exec(`
		INSERT INTO session_links (
			claude_id, agy_id, workspace, title, claude_turns_synced, agy_turns_synced,
			claude_last_uuid, claude_mtime, agy_mtime, engine, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(claude_id) DO UPDATE SET
			agy_id = excluded.agy_id,
			workspace = excluded.workspace,
			title = excluded.title,
			claude_turns_synced = excluded.claude_turns_synced,
			agy_turns_synced = excluded.agy_turns_synced,
			claude_last_uuid = excluded.claude_last_uuid,
			claude_mtime = excluded.claude_mtime,
			agy_mtime = excluded.agy_mtime,
			engine = excluded.engine,
			updated_at = excluded.updated_at`,
		l.ClaudeID, l.AgyID, l.Workspace, l.Title, l.ClaudeTurnsSynced, l.AgyTurnsSynced,
		l.ClaudeLastUUID, l.ClaudeMtime, l.AgyMtime, l.Engine, l.UpdatedAt)
	return err
}

func (s *Store) UpdateLinkWorkspace(sessionID, newWorkspace string) error {
	_, err := s.db.Exec(`
		UPDATE session_links SET workspace = ?, updated_at = ?
		WHERE claude_id = ? OR agy_id = ?`,
		newWorkspace, time.Now().Unix(), sessionID, sessionID)
	return err
}

func (s *Store) GetFileSync(kind, scope, relPath string) (*FileSyncRecord, error) {
	row := s.db.QueryRow(`
		SELECT kind, scope, rel_path, claude_hash, agy_hash, claude_mtime, agy_mtime, synced_at
		FROM file_sync_state WHERE kind = ? AND scope = ? AND rel_path = ?`,
		kind, scope, relPath)
	var r FileSyncRecord
	err := row.Scan(&r.Kind, &r.Scope, &r.RelPath, &r.ClaudeHash, &r.AgyHash,
		&r.ClaudeMtime, &r.AgyMtime, &r.SyncedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) UpsertFileSync(r FileSyncRecord) error {
	if r.SyncedAt == 0 {
		r.SyncedAt = time.Now().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO file_sync_state (
			kind, scope, rel_path, claude_hash, agy_hash, claude_mtime, agy_mtime, synced_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(kind, scope, rel_path) DO UPDATE SET
			claude_hash = excluded.claude_hash,
			agy_hash = excluded.agy_hash,
			claude_mtime = excluded.claude_mtime,
			agy_mtime = excluded.agy_mtime,
			synced_at = excluded.synced_at`,
		r.Kind, r.Scope, r.RelPath, r.ClaudeHash, r.AgyHash,
		r.ClaudeMtime, r.AgyMtime, r.SyncedAt)
	return err
}

func (s *Store) BackupFile(srcPath string) (string, error) {
	if _, err := os.Stat(srcPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	backupDir := filepath.Join(s.stateDir, "backups", time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(srcPath))
	dst := filepath.Join(backupDir, fmt.Sprintf("%s_%s", hex.EncodeToString(h[:4]), filepath.Base(srcPath)))
	in, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return "", err
	}
	return dst, out.Sync()
}

func (s *Store) scanLink(row *sql.Row) (*SessionLink, error) {
	var l SessionLink
	err := row.Scan(&l.ID, &l.ClaudeID, &l.AgyID, &l.Workspace, &l.Title,
		&l.ClaudeTurnsSynced, &l.AgyTurnsSynced, &l.ClaudeLastUUID,
		&l.ClaudeMtime, &l.AgyMtime, &l.Engine, &l.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}
