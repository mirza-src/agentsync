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

	"github.com/mirza-src/agentsync/internal/model"
)

type Store struct {
	db       *sql.DB
	stateDir string
}

// SessionLink tracks a synchronized session pair between two agent providers
// (canonicalized with LeftProvider <= RightProvider lexicographically).
type SessionLink struct {
	ID               int64
	LeftProvider     model.Source
	LeftID           string
	RightProvider    model.Source
	RightID          string
	Workspace        string
	Title            string
	LeftTurnsSynced  int
	RightTurnsSynced int
	LeftCursor       string
	RightCursor      string
	Engine           string
	UpdatedAt        int64
}

func (l *SessionLink) IDFor(p model.Source) string {
	if l.LeftProvider == p {
		return l.LeftID
	}
	if l.RightProvider == p {
		return l.RightID
	}
	return ""
}

func (l *SessionLink) TurnsSyncedFor(p model.Source) int {
	if l.LeftProvider == p {
		return l.LeftTurnsSynced
	}
	if l.RightProvider == p {
		return l.RightTurnsSynced
	}
	return 0
}

func (l *SessionLink) SetTurnsSyncedFor(p model.Source, n int) {
	if l.LeftProvider == p {
		l.LeftTurnsSynced = n
	} else if l.RightProvider == p {
		l.RightTurnsSynced = n
	}
}

func (l *SessionLink) CursorFor(p model.Source) string {
	if l.LeftProvider == p {
		return l.LeftCursor
	}
	if l.RightProvider == p {
		return l.RightCursor
	}
	return ""
}

func (l *SessionLink) SetCursorFor(p model.Source, c string) {
	if l.LeftProvider == p {
		l.LeftCursor = c
	} else if l.RightProvider == p {
		l.RightCursor = c
	}
}

func (l *SessionLink) Other(p model.Source) (model.Source, string) {
	if l.LeftProvider == p {
		return l.RightProvider, l.RightID
	}
	if l.RightProvider == p {
		return l.LeftProvider, l.LeftID
	}
	return "", ""
}

type FileSyncRecord struct {
	Kind          string
	Scope         string
	RelPath       string
	LeftProvider  model.Source
	RightProvider model.Source
	LeftHash      string
	RightHash     string
	LeftMtime     int64
	RightMtime    int64
	SyncedAt      int64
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

func (s *Store) StateDir() string { return s.stateDir }

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS session_links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	left_provider TEXT NOT NULL,
	left_id TEXT NOT NULL,
	right_provider TEXT NOT NULL,
	right_id TEXT NOT NULL,
	workspace TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	left_turns_synced INTEGER NOT NULL DEFAULT 0,
	right_turns_synced INTEGER NOT NULL DEFAULT 0,
	left_cursor TEXT NOT NULL DEFAULT '',
	right_cursor TEXT NOT NULL DEFAULT '',
	engine TEXT NOT NULL DEFAULT 'native',
	updated_at INTEGER NOT NULL DEFAULT 0,
	UNIQUE(left_provider, left_id, right_provider),
	UNIQUE(right_provider, right_id, left_provider)
);

CREATE TABLE IF NOT EXISTS file_sync_state (
	kind TEXT NOT NULL,
	scope TEXT NOT NULL,
	rel_path TEXT NOT NULL,
	left_provider TEXT NOT NULL,
	right_provider TEXT NOT NULL,
	left_hash TEXT NOT NULL DEFAULT '',
	right_hash TEXT NOT NULL DEFAULT '',
	left_mtime INTEGER NOT NULL DEFAULT 0,
	right_mtime INTEGER NOT NULL DEFAULT 0,
	synced_at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (kind, scope, rel_path, left_provider, right_provider)
);
`
	_, err := s.db.Exec(schema)
	return err
}

func canonicalOrder(p1 model.Source, id1 string, p2 model.Source, id2 string) (model.Source, string, model.Source, string, bool) {
	if string(p1) <= string(p2) {
		return p1, id1, p2, id2, false
	}
	return p2, id2, p1, id1, true
}

func (s *Store) GetPairLink(srcProvider model.Source, srcID string, dstProvider model.Source) (*SessionLink, error) {
	if string(srcProvider) <= string(dstProvider) {
		return s.scanLink(s.db.QueryRow(`
			SELECT id, left_provider, left_id, right_provider, right_id, workspace, title,
			       left_turns_synced, right_turns_synced, left_cursor, right_cursor, engine, updated_at
			FROM session_links
			WHERE left_provider = ? AND left_id = ? AND right_provider = ?`,
			string(srcProvider), srcID, string(dstProvider)))
	}
	return s.scanLink(s.db.QueryRow(`
		SELECT id, left_provider, left_id, right_provider, right_id, workspace, title,
		       left_turns_synced, right_turns_synced, left_cursor, right_cursor, engine, updated_at
		FROM session_links
		WHERE left_provider = ? AND right_provider = ? AND right_id = ?`,
		string(dstProvider), string(srcProvider), srcID))
}

func (s *Store) FindLinksForSession(prov model.Source, id string) ([]SessionLink, error) {
	rows, err := s.db.Query(`
		SELECT id, left_provider, left_id, right_provider, right_id, workspace, title,
		       left_turns_synced, right_turns_synced, left_cursor, right_cursor, engine, updated_at
		FROM session_links
		WHERE (left_provider = ? AND left_id = ?) OR (right_provider = ? AND right_id = ?)`,
		string(prov), id, string(prov), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLinks(rows)
}

// Convenience helpers for hooks (Claude <-> Agy).
func (s *Store) GetLinkByClaudeID(claudeID string) (*SessionLink, error) {
	return s.GetPairLink(model.SourceClaude, claudeID, model.SourceAgy)
}

func (s *Store) GetLinkByAgyID(agyID string) (*SessionLink, error) {
	return s.GetPairLink(model.SourceAgy, agyID, model.SourceClaude)
}

func (s *Store) ListLinks() ([]SessionLink, error) {
	rows, err := s.db.Query(`
		SELECT id, left_provider, left_id, right_provider, right_id, workspace, title,
		       left_turns_synced, right_turns_synced, left_cursor, right_cursor, engine, updated_at
		FROM session_links ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLinks(rows)
}

func (s *Store) UpsertLink(l SessionLink) error {
	lp, lid, rp, rid, swapped := canonicalOrder(l.LeftProvider, l.LeftID, l.RightProvider, l.RightID)
	lTurns, rTurns := l.LeftTurnsSynced, l.RightTurnsSynced
	lCur, rCur := l.LeftCursor, l.RightCursor
	if swapped {
		lTurns, rTurns = rTurns, lTurns
		lCur, rCur = rCur, lCur
	}
	if l.UpdatedAt == 0 {
		l.UpdatedAt = time.Now().Unix()
	}
	if l.Engine == "" {
		l.Engine = "native"
	}
	_, err := s.db.Exec(`
		INSERT INTO session_links (
			left_provider, left_id, right_provider, right_id, workspace, title,
			left_turns_synced, right_turns_synced, left_cursor, right_cursor, engine, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(left_provider, left_id, right_provider) DO UPDATE SET
			right_id = excluded.right_id,
			workspace = excluded.workspace,
			title = excluded.title,
			left_turns_synced = excluded.left_turns_synced,
			right_turns_synced = excluded.right_turns_synced,
			left_cursor = excluded.left_cursor,
			right_cursor = excluded.right_cursor,
			engine = excluded.engine,
			updated_at = excluded.updated_at`,
		string(lp), lid, string(rp), rid, l.Workspace, l.Title,
		lTurns, rTurns, lCur, rCur, l.Engine, l.UpdatedAt)
	return err
}

func (s *Store) UpdateLinkWorkspace(prov model.Source, sessionID, newWorkspace string) error {
	_, err := s.db.Exec(`
		UPDATE session_links SET workspace = ?, updated_at = ?
		WHERE (left_provider = ? AND left_id = ?) OR (right_provider = ? AND right_id = ?)`,
		newWorkspace, time.Now().Unix(), string(prov), sessionID, string(prov), sessionID)
	return err
}

func (s *Store) GetFileSync(kind, scope, relPath string, p1, p2 model.Source) (*FileSyncRecord, error) {
	lp, _, rp, _, _ := canonicalOrder(p1, "", p2, "")
	row := s.db.QueryRow(`
		SELECT kind, scope, rel_path, left_provider, right_provider,
		       left_hash, right_hash, left_mtime, right_mtime, synced_at
		FROM file_sync_state
		WHERE kind = ? AND scope = ? AND rel_path = ? AND left_provider = ? AND right_provider = ?`,
		kind, scope, relPath, string(lp), string(rp))
	var r FileSyncRecord
	var lps, rps string
	err := row.Scan(&r.Kind, &r.Scope, &r.RelPath, &lps, &rps,
		&r.LeftHash, &r.RightHash, &r.LeftMtime, &r.RightMtime, &r.SyncedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.LeftProvider = model.Source(lps)
	r.RightProvider = model.Source(rps)
	return &r, nil
}

func (s *Store) UpsertFileSync(r FileSyncRecord) error {
	lp, _, rp, _, swapped := canonicalOrder(r.LeftProvider, "", r.RightProvider, "")
	lh, rh := r.LeftHash, r.RightHash
	lm, rm := r.LeftMtime, r.RightMtime
	if swapped {
		lh, rh = rh, lh
		lm, rm = rm, lm
	}
	if r.SyncedAt == 0 {
		r.SyncedAt = time.Now().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO file_sync_state (
			kind, scope, rel_path, left_provider, right_provider,
			left_hash, right_hash, left_mtime, right_mtime, synced_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(kind, scope, rel_path, left_provider, right_provider) DO UPDATE SET
			left_hash = excluded.left_hash,
			right_hash = excluded.right_hash,
			left_mtime = excluded.left_mtime,
			right_mtime = excluded.right_mtime,
			synced_at = excluded.synced_at`,
		r.Kind, r.Scope, r.RelPath, string(lp), string(rp),
		lh, rh, lm, rm, r.SyncedAt)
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
	var lp, rp string
	err := row.Scan(&l.ID, &lp, &l.LeftID, &rp, &l.RightID, &l.Workspace, &l.Title,
		&l.LeftTurnsSynced, &l.RightTurnsSynced, &l.LeftCursor, &l.RightCursor, &l.Engine, &l.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	l.LeftProvider = model.Source(lp)
	l.RightProvider = model.Source(rp)
	return &l, nil
}

func scanLinks(rows *sql.Rows) ([]SessionLink, error) {
	var out []SessionLink
	for rows.Next() {
		var l SessionLink
		var lp, rp string
		if err := rows.Scan(&l.ID, &lp, &l.LeftID, &rp, &l.RightID, &l.Workspace, &l.Title,
			&l.LeftTurnsSynced, &l.RightTurnsSynced, &l.LeftCursor, &l.RightCursor, &l.Engine, &l.UpdatedAt); err != nil {
			return nil, err
		}
		l.LeftProvider = model.Source(lp)
		l.RightProvider = model.Source(rp)
		out = append(out, l)
	}
	return out, rows.Err()
}
