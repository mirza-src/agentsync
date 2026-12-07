package opencode

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/mirza-src/agentsync/internal/model"
)

const minimalSchema = `
CREATE TABLE IF NOT EXISTS project (
	id TEXT PRIMARY KEY,
	worktree TEXT NOT NULL,
	vcs TEXT,
	name TEXT,
	icon_url TEXT,
	icon_url_override TEXT,
	icon_color TEXT,
	time_created INTEGER NOT NULL,
	time_updated INTEGER NOT NULL,
	time_initialized INTEGER,
	time_active INTEGER DEFAULT 0 NOT NULL,
	time_archived INTEGER,
	sandboxes TEXT NOT NULL DEFAULT '[]',
	commands TEXT
);
CREATE TABLE IF NOT EXISTS session_v2 (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	workspace_id TEXT,
	parent_id TEXT,
	fork_session_id TEXT,
	fork_boundary TEXT,
	slug TEXT NOT NULL,
	directory TEXT NOT NULL,
	path TEXT,
	title TEXT,
	version TEXT NOT NULL DEFAULT '2.2.6',
	share_url TEXT,
	summary_additions INTEGER,
	summary_deletions INTEGER,
	summary_files INTEGER,
	summary_diffs TEXT,
	metadata TEXT,
	cost REAL DEFAULT 0 NOT NULL,
	tokens_input INTEGER DEFAULT 0 NOT NULL,
	tokens_output INTEGER DEFAULT 0 NOT NULL,
	tokens_reasoning INTEGER DEFAULT 0 NOT NULL,
	tokens_cache_read INTEGER DEFAULT 0 NOT NULL,
	tokens_cache_write INTEGER DEFAULT 0 NOT NULL,
	revert TEXT,
	permission TEXT,
	agent TEXT,
	model TEXT,
	time_created INTEGER NOT NULL,
	time_updated INTEGER NOT NULL,
	time_idle INTEGER,
	time_viewed INTEGER,
	idle_outcome TEXT,
	time_compacting INTEGER,
	time_archived INTEGER,
	time_suspended INTEGER,
	resume_attempts INTEGER DEFAULT 0 NOT NULL,
	time_busy INTEGER
);
CREATE TABLE IF NOT EXISTS session_message (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	type TEXT NOT NULL,
	seq INTEGER NOT NULL,
	time_created INTEGER NOT NULL,
	time_updated INTEGER NOT NULL,
	data TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS session_message_session_seq_idx ON session_message(session_id, seq);
`

type userData struct {
	Time   timeInfo `json:"time"`
	Text   string   `json:"text"`
	Files  []any    `json:"files"`
	Agents []any    `json:"agents"`
}

type timeInfo struct {
	Created   int64 `json:"created"`
	Streamed  int64 `json:"streamed,omitempty"`
	Completed int64 `json:"completed,omitempty"`
}

type assistantData struct {
	Time      timeInfo         `json:"time"`
	Agent     string           `json:"agent,omitempty"`
	Model     map[string]any   `json:"model,omitempty"`
	Content   []contentPart    `json:"content"`
	Finish    string           `json:"finish,omitempty"`
	RawFinish string           `json:"rawFinish,omitempty"`
	Cost      float64          `json:"cost"`
	Tokens    map[string]any   `json:"tokens,omitempty"`
}

type toolState struct {
	Status  string         `json:"status"`
	Input   map[string]any `json:"input,omitempty"`
	Content []contentPart  `json:"content,omitempty"`
}

type contentPart struct {
	Type     string          `json:"type"`
	ID       string          `json:"id,omitempty"`
	Text     string          `json:"text,omitempty"`
	Name     string          `json:"name,omitempty"`
	Tool     string          `json:"tool,omitempty"`
	Executed *bool           `json:"executed,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"`
	State    *toolState      `json:"state,omitempty"`
}

func DBPath(dataDir string) string {
	return filepath.Join(dataDir, "opencode.db")
}

func openSQLite(path string, readonly bool) (*sql.DB, error) {
	if readonly {
		return sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	}
	return sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
}

// ReadSession loads a single OpenCode v2 session from opencode.db.
func ReadSession(dataDir, sessionID string) (*model.Session, error) {
	dbPath := DBPath(dataDir)
	if _, err := os.Stat(dbPath); err != nil {
		return nil, err
	}
	db, err := openSQLite(dbPath, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	var directory string
	var title sql.NullString
	var createdMs, updatedMs int64
	err = db.QueryRow(`SELECT directory, title, time_created, time_updated FROM session_v2 WHERE id = ?`, sessionID).
		Scan(&directory, &title, &createdMs, &updatedMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}

	return readSessionFromDB(db, dbPath, sessionID, directory, title.String, createdMs, updatedMs)
}

func readSessionFromDB(db *sql.DB, dbPath, sessionID, directory, rawTitle string, createdMs, updatedMs int64) (*model.Session, error) {
	sess := &model.Session{
		Source:    model.SourceOpenCode,
		ID:        sessionID,
		Workspace: filepath.Clean(directory),
		Title:     strings.TrimSpace(rawTitle),
		CreatedAt: time.UnixMilli(createdMs).UTC(),
		UpdatedAt: time.UnixMilli(updatedMs).UTC(),
		FilePath:  dbPath,
	}

	rows, err := db.Query(`SELECT id, type, seq, time_created, data FROM session_message WHERE session_id = ? AND type IN ('user', 'assistant') ORDER BY seq ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var msgID, msgType, rawData string
		var seq int
		var tsMs int64
		if err := rows.Scan(&msgID, &msgType, &seq, &tsMs, &rawData); err != nil {
			continue
		}
		turn, ok := parseMessage(msgID, msgType, seq, tsMs, rawData)
		if ok {
			sess.Turns = append(sess.Turns, turn)
		}
	}

	if sess.Title == "" {
		for _, t := range sess.Turns {
			if t.Role == model.RoleUser && strings.TrimSpace(t.Content) != "" {
				sess.Title = firstLineTitle(t.Content)
				break
			}
		}
	}
	if sess.Title == "" {
		sess.Title = sessionID
	}
	return sess, nil
}

func parseMessage(id, msgType string, seq int, tsMs int64, raw string) (model.Turn, bool) {
	ts := time.UnixMilli(tsMs).UTC()
	switch msgType {
	case "user":
		var u userData
		if err := json.Unmarshal([]byte(raw), &u); err != nil {
			return model.Turn{}, false
		}
		text := strings.TrimSpace(u.Text)
		if text == "" {
			return model.Turn{}, false
		}
		return model.Turn{
			ID:          id,
			Role:        model.RoleUser,
			Content:     text,
			Timestamp:   ts,
			SourceIndex: seq,
		}, true

	case "assistant":
		var a assistantData
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return model.Turn{}, false
		}
		var textParts []string
		var toolCalls []model.ToolCall
		var thinking string
		for _, p := range a.Content {
			switch p.Type {
			case "text":
				if s := strings.TrimSpace(p.Text); s != "" {
					textParts = append(textParts, s)
				}
			case "reasoning":
				if thinking == "" {
					thinking = strings.TrimSpace(p.Text)
				}
			case "tool", "tool-invocation", "tool_use":
				name := p.Name
				if name == "" {
					name = p.Tool
				}
				var args map[string]any
				if p.State != nil && len(p.State.Input) > 0 {
					args = p.State.Input
				} else if len(p.Input) > 0 {
					_ = json.Unmarshal(p.Input, &args)
				}
				if tc, ok := model.NormalizeToolCall(p.ID, name, args); ok {
					if p.State != nil && len(p.State.Content) > 0 {
						var resParts []string
						for _, rc := range p.State.Content {
							if s := strings.TrimSpace(rc.Text); s != "" {
								resParts = append(resParts, s)
							}
						}
						tc.Result = strings.Join(resParts, "\n")
					}
					toolCalls = append(toolCalls, tc)
				}
			}
		}
		if len(textParts) == 0 && len(toolCalls) == 0 {
			return model.Turn{}, false
		}
		return model.Turn{
			ID:          id,
			Role:        model.RoleAssistant,
			Content:     strings.Join(textParts, "\n\n"),
			Thinking:    thinking,
			ToolCalls:   toolCalls,
			Timestamp:   ts,
			SourceIndex: seq,
		}, true
	}
	return model.Turn{}, false
}

// ListSessions returns all top-level non-archived OpenCode v2 sessions.
func ListSessions(dataDir, workspaceFilter string) ([]model.Session, error) {
	dbPath := DBPath(dataDir)
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	db, err := openSQLite(dbPath, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	var exists string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='session_v2'`).Scan(&exists); err != nil {
		return nil, nil
	}

	rows, err := db.Query(`SELECT id, directory, title, time_created, time_updated FROM session_v2 WHERE parent_id IS NULL AND time_archived IS NULL ORDER BY time_updated DESC`)
	if err != nil {
		return nil, err
	}
	type sessMeta struct {
		id        string
		dir       string
		title     string
		createdMs int64
		updatedMs int64
	}
	var metas []sessMeta
	cleanFilter := ""
	if workspaceFilter != "" {
		cleanFilter = filepath.Clean(workspaceFilter)
	}
	for rows.Next() {
		var m sessMeta
		var title sql.NullString
		if err := rows.Scan(&m.id, &m.dir, &title, &m.createdMs, &m.updatedMs); err != nil {
			continue
		}
		if cleanFilter != "" && filepath.Clean(m.dir) != cleanFilter {
			continue
		}
		m.title = title.String
		metas = append(metas, m)
	}
	rows.Close()

	var out []model.Session
	for _, m := range metas {
		s, err := readSessionFromDB(db, dbPath, m.id, m.dir, m.title, m.createdMs, m.updatedMs)
		if err != nil || len(s.Turns) == 0 {
			continue
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// FindSession locates an OpenCode session by exact ID or unique prefix.
func FindSession(dataDir, idOrPrefix string) (*model.Session, error) {
	sessions, err := ListSessions(dataDir, "")
	if err != nil {
		return nil, err
	}
	var matches []model.Session
	for _, s := range sessions {
		if s.ID == idOrPrefix {
			return &s, nil
		}
		if strings.HasPrefix(s.ID, idOrPrefix) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 1 {
		return &matches[0], nil
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("ambiguous opencode session prefix %q (%d matches)", idOrPrefix, len(matches))
	}
	return nil, os.ErrNotExist
}

// DiscoverProjects returns discovered OpenCode workspaces with session counts.
func DiscoverProjects(dataDir string) ([]model.ProjectInfo, error) {
	sessions, err := ListSessions(dataDir, "")
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]*model.ProjectInfo)
	for _, s := range sessions {
		if s.Workspace == "" {
			continue
		}
		ws := filepath.Clean(s.Workspace)
		p, ok := byPath[ws]
		if !ok {
			p = &model.ProjectInfo{
				Path:   ws,
				Counts: map[model.Source]int{},
			}
			byPath[ws] = p
		}
		p.Counts[model.SourceOpenCode]++
		if s.UpdatedAt.After(p.LastModified) {
			p.LastModified = s.UpdatedAt
		}
	}
	out := make([]model.ProjectInfo, 0, len(byPath))
	for _, p := range byPath {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out, nil
}

// IsSynthesizedSession reports whether an OpenCode v2 session was synthesized purely by
// agentsync (at least one assistant message with providerID "agentsync" and zero native assistant messages).
func IsSynthesizedSession(dataDir, sessionID string) bool {
	dbPath := DBPath(dataDir)
	if _, err := os.Stat(dbPath); err != nil {
		return false
	}
	db, err := openSQLite(dbPath, true)
	if err != nil {
		return false
	}
	defer db.Close()

	var synthCount, nativeCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_message WHERE session_id = ? AND type = 'assistant' AND data LIKE '%"providerID":"agentsync"%'`, sessionID).Scan(&synthCount); err != nil || synthCount == 0 {
		return false
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_message WHERE session_id = ? AND type = 'assistant' AND data NOT LIKE '%"providerID":"agentsync"%'`, sessionID).Scan(&nativeCount); err != nil || nativeCount > 0 {
		return false
	}
	return true
}

// ReplaceSession rewrites an existing OpenCode v2 session in place (preserving sessionID).
func ReplaceSession(dataDir, workspace, sessionID, title string, turns []model.Turn) (string, string, error) {
	if sessionID != "" {
		dbPath := DBPath(dataDir)
		if _, err := os.Stat(dbPath); err == nil {
			if db, oerr := openSQLite(dbPath, false); oerr == nil {
				_, _ = db.Exec(`DELETE FROM session_message WHERE session_id = ?`, sessionID)
				_, _ = db.Exec(`DELETE FROM session_v2 WHERE id = ?`, sessionID)
				_ = db.Close()
			}
		}
	}
	return CreateOrAppendSession(dataDir, workspace, sessionID, title, turns)
}

// CreateOrAppendSession inserts a new OpenCode v2 session (or appends new turns) into opencode.db.
func CreateOrAppendSession(dataDir, workspace, sessionID, title string, turns []model.Turn) (string, string, error) {
	if workspace == "" {
		return "", "", fmt.Errorf("workspace is required")
	}
	ws := filepath.Clean(workspace)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", "", err
	}
	dbPath := DBPath(dataDir)
	db, err := openSQLite(dbPath, false)
	if err != nil {
		return "", "", err
	}
	defer db.Close()

	if _, err := db.Exec(minimalSchema); err != nil {
		return "", "", fmt.Errorf("init opencode schema: %w", err)
	}

	nowMs := time.Now().UTC().UnixMilli()
	projID, err := ensureProject(db, ws, nowMs)
	if err != nil {
		return "", "", err
	}

	if sessionID == "" {
		sessionID = "ses_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	}

	tx, err := db.Begin()
	if err != nil {
		return "", "", err
	}

	var existingID string
	err = tx.QueryRow(`SELECT id FROM session_v2 WHERE id = ?`, sessionID).Scan(&existingID)
	existed := err == nil && existingID != ""

	createdMs := nowMs
	if len(turns) > 0 && !turns[0].Timestamp.IsZero() {
		createdMs = turns[0].Timestamp.UTC().UnixMilli()
	}
	updatedMs := createdMs
	for _, t := range turns {
		if !t.Timestamp.IsZero() {
			if ms := t.Timestamp.UTC().UnixMilli(); ms > updatedMs {
				updatedMs = ms
			}
		}
	}

	if title == "" && len(turns) > 0 {
		title = firstLineTitle(turns[0].Content)
	}
	if title == "" {
		title = sessionID
	}

	if !existed {
		slug := "agentsync-" + sessionID[max(0, len(sessionID)-8):]
		if _, err := tx.Exec(`
			INSERT INTO session_v2 (
				id, project_id, slug, directory, title, version, agent,
				time_created, time_updated, time_idle, idle_outcome, resume_attempts
			) VALUES (?, ?, ?, ?, ?, '2.2.6', 'build', ?, ?, ?, 'succeeded', 0)`,
			sessionID, projID, slug, ws, title, createdMs, updatedMs, updatedMs); err != nil {
			_ = tx.Rollback()
			return "", "", fmt.Errorf("insert session_v2: %w", err)
		}
	}

	var nextSeq int
	_ = tx.QueryRow(`SELECT COALESCE(MAX(seq) + 1, 1) FROM session_message WHERE session_id = ?`, sessionID).Scan(&nextSeq)

	for _, t := range turns {
		text := t.RenderedText()
		tsMs := nowMs
		if !t.Timestamp.IsZero() {
			tsMs = t.Timestamp.UTC().UnixMilli()
		}
		msgID := "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]

		var msgType string
		var dataBytes []byte
		if t.Role == model.RoleUser {
			if text == "" {
				continue
			}
			msgType = "user"
			dataBytes, _ = json.Marshal(userData{
				Time:   timeInfo{Created: tsMs},
				Text:   text,
				Files:  []any{},
				Agents: []any{},
			})
		} else {
			var parts []contentPart
			if thinking := strings.TrimSpace(t.Thinking); thinking != "" {
				parts = append(parts, contentPart{Type: "reasoning", Text: thinking})
			}
			if text != "" {
				parts = append(parts, contentPart{Type: "text", Text: text})
			}
			for _, tc := range t.ToolCalls {
				toolName, toolInput := tc.ToOpenCode()
				if toolName == "" {
					continue
				}
				callID := tc.ID
				if callID == "" {
					callID = "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
				}
				executed := false
				parts = append(parts, contentPart{
					Type:     "tool",
					ID:       callID,
					Name:     toolName,
					Executed: &executed,
					State: &toolState{
						Status: "completed",
						Input:  toolInput,
						Content: []contentPart{
							{Type: "text", Text: tc.ResultText()},
						},
					},
				})
			}
			if len(parts) == 0 {
				continue
			}
			msgType = "assistant"
			dataBytes, _ = json.Marshal(assistantData{
				Time:      timeInfo{Created: tsMs, Streamed: tsMs, Completed: tsMs},
				Agent:     "build",
				Model:     map[string]any{"id": "agentsync", "providerID": "agentsync", "variant": "default"},
				Content:   parts,
				Finish:    "stop",
				RawFinish: "end_turn",
				Cost:      0,
				Tokens: map[string]any{
					"input": 0, "output": 0, "reasoning": 0,
					"cache": map[string]any{"read": 0, "write": 0},
				},
			})
		}

		if _, err := tx.Exec(`
			INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			msgID, sessionID, msgType, nextSeq, tsMs, tsMs, string(dataBytes)); err != nil {
			_ = tx.Rollback()
			return "", "", fmt.Errorf("insert session_message: %w", err)
		}
		nextSeq++
		if tsMs > updatedMs {
			updatedMs = tsMs
		}
	}

	// Trailing idle marker so OpenCode considers the session cleanly idle.
	idleID := "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	idleData, _ := json.Marshal(map[string]any{
		"time":    map[string]any{"created": updatedMs},
		"outcome": "succeeded",
	})
	_, _ = tx.Exec(`
		INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
		VALUES (?, ?, 'idle', ?, ?, ?, ?)`,
		idleID, sessionID, nextSeq, updatedMs, updatedMs, string(idleData))

	_, _ = tx.Exec(`UPDATE session_v2 SET time_updated = ?, time_idle = ?, idle_outcome = 'succeeded' WHERE id = ?`,
		updatedMs, updatedMs, sessionID)

	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return sessionID, dbPath, nil
}

// MoveSession relocates an OpenCode session to targetWorkspace by updating session_v2.project_id and directory.
func MoveSession(dataDir, sessionID, targetWorkspace string) (string, string, error) {
	sess, err := FindSession(dataDir, sessionID)
	if err != nil {
		return "", "", err
	}
	oldWS := sess.Workspace
	ws := filepath.Clean(targetWorkspace)
	dbPath := DBPath(dataDir)

	db, err := openSQLite(dbPath, false)
	if err != nil {
		return oldWS, dbPath, err
	}
	defer db.Close()

	projID, err := ensureProject(db, ws, time.Now().UTC().UnixMilli())
	if err != nil {
		return oldWS, dbPath, err
	}
	if _, err := db.Exec(`UPDATE session_v2 SET project_id = ?, directory = ? WHERE id = ?`, projID, ws, sess.ID); err != nil {
		return oldWS, dbPath, err
	}
	return oldWS, dbPath, nil
}

func ensureProject(db *sql.DB, worktree string, nowMs int64) (string, error) {
	var id string
	err := db.QueryRow(`SELECT id FROM project WHERE worktree = ? LIMIT 1`, worktree).Scan(&id)
	if err == nil && id != "" {
		return id, nil
	}
	h := sha1.Sum([]byte(worktree))
	id = hex.EncodeToString(h[:])
	vcs := ""
	if fi, serr := os.Stat(filepath.Join(worktree, ".git")); serr == nil && fi != nil {
		vcs = "git"
	}
	_, err = db.Exec(`
		INSERT OR IGNORE INTO project (id, worktree, vcs, time_created, time_updated, time_active, sandboxes)
		VALUES (?, ?, ?, ?, ?, ?, '[]')`,
		id, worktree, vcs, nowMs, nowMs, nowMs)
	return id, err
}

func firstLineTitle(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if len(s) > 72 {
		return s[:69] + "..."
	}
	return s
}
