package agy

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/mirza-src/agentsync/internal/model"
)

const convSchema = `
CREATE TABLE IF NOT EXISTS trajectory_meta (
	trajectory_id TEXT PRIMARY KEY,
	cascade_id TEXT,
	trajectory_type INTEGER,
	source INTEGER
);
CREATE TABLE IF NOT EXISTS steps (
	idx INTEGER PRIMARY KEY,
	step_type INTEGER NOT NULL DEFAULT 0,
	status INTEGER NOT NULL DEFAULT 0,
	has_subtrajectory NUMERIC NOT NULL DEFAULT false,
	metadata BLOB,
	error_details BLOB,
	permissions BLOB,
	task_details BLOB,
	render_info BLOB,
	step_payload BLOB,
	step_format INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_steps_status ON steps(status);
CREATE INDEX IF NOT EXISTS idx_steps_step_type ON steps(step_type);
CREATE TABLE IF NOT EXISTS gen_metadata (
	idx INTEGER PRIMARY KEY,
	data BLOB,
	size INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS executor_metadata (
	idx INTEGER PRIMARY KEY,
	data BLOB
);
CREATE TABLE IF NOT EXISTS parent_references (
	idx INTEGER PRIMARY KEY,
	data BLOB
);
CREATE TABLE IF NOT EXISTS trajectory_metadata_blob (
	id TEXT PRIMARY KEY DEFAULT "main",
	data BLOB
);
CREATE TABLE IF NOT EXISTS battle_mode_infos (
	idx INTEGER PRIMARY KEY,
	data BLOB
);
`

const summariesSchema = `
CREATE TABLE IF NOT EXISTS conversation_summaries (
	conversation_id TEXT PRIMARY KEY,
	title TEXT NOT NULL DEFAULT "",
	preview TEXT NOT NULL DEFAULT "",
	step_count INTEGER NOT NULL DEFAULT 0,
	last_modified_time DATETIME NOT NULL,
	workspace_uris TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT "",
	source TEXT NOT NULL DEFAULT "",
	project_id TEXT NOT NULL DEFAULT "",
	agent_name TEXT NOT NULL DEFAULT "",
	parent_conversation_id TEXT NOT NULL DEFAULT "",
	nesting_depth INTEGER NOT NULL DEFAULT 0,
	battle_id TEXT NOT NULL DEFAULT "",
	winning_conversation_id TEXT NOT NULL DEFAULT "",
	not_fully_idle NUMERIC NOT NULL DEFAULT false,
	killed NUMERIC NOT NULL DEFAULT false,
	last_user_input_time DATETIME NOT NULL,
	last_user_input_step_index INTEGER NOT NULL DEFAULT -1,
	app_data_dir TEXT NOT NULL DEFAULT "",
	raw_summary BLOB,
	group_id TEXT NOT NULL DEFAULT ""
);
CREATE INDEX IF NOT EXISTS idx_conversation_summaries_last_user_input_time ON conversation_summaries(last_user_input_time);
CREATE INDEX IF NOT EXISTS idx_conversation_summaries_last_modified_time ON conversation_summaries(last_modified_time);
`

func PathToURI(absPath string) string {
	clean := filepath.Clean(absPath)
	u := url.URL{Scheme: "file", Path: clean}
	return u.String()
}

func URIToPath(uri string) string {
	if strings.HasPrefix(uri, "file://") {
		if u, err := url.Parse(uri); err == nil && u.Path != "" {
			return filepath.Clean(u.Path)
		}
		return filepath.Clean(strings.TrimPrefix(uri, "file://"))
	}
	if uri == "" {
		return ""
	}
	return filepath.Clean(uri)
}

func ConversationDBPath(agyDir, convID string) string {
	return filepath.Join(agyDir, "conversations", convID+".db")
}

func SummariesDBPath(agyDir string) string {
	return filepath.Join(agyDir, "conversation_summaries.db")
}

func openSQLite(path string, readonly bool) (*sql.DB, error) {
	dsn := path + "?_pragma=busy_timeout(5000)"
	if readonly {
		dsn = "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
	} else {
		dsn = path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	}
	return sql.Open("sqlite", dsn)
}

type summaryMeta struct {
	title     string
	workspace string
}

// ReadSession reads an Antigravity conversation from its native SQLite DB (and summaries/annotations).
func ReadSession(agyDir, convID string) (*model.Session, error) {
	title, ws := readSummaryMeta(agyDir, convID)
	return readSessionWithSummary(agyDir, convID, summaryMeta{title: title, workspace: ws})
}

func readSessionWithSummary(agyDir, convID string, sum summaryMeta) (*model.Session, error) {
	dbPath := ConversationDBPath(agyDir, convID)
	info, err := os.Stat(dbPath)
	if err != nil {
		return nil, err
	}

	db, err := openSQLite(dbPath, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	sess := &model.Session{
		Source:    model.SourceAgy,
		ID:        convID,
		FilePath:  dbPath,
		UpdatedAt: info.ModTime(),
	}

	var metaBlob []byte
	if err := db.QueryRow(`SELECT data FROM trajectory_metadata_blob LIMIT 1`).Scan(&metaBlob); err == nil && len(metaBlob) > 0 {
		if uri := decodeTrajectoryWorkspace(metaBlob); uri != "" {
			sess.Workspace = URIToPath(uri)
		}
	}

	rows, err := db.Query(`SELECT idx, step_type, step_payload FROM steps WHERE step_type IN (14, 15, 132) ORDER BY idx ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	toolResults := make(map[string]string)
	for rows.Next() {
		var idx, stepType int
		var payload []byte
		if err := rows.Scan(&idx, &stepType, &payload); err != nil {
			continue
		}
		if stepType == StepTypeToolExecution {
			if callID, out := decodeToolExecutionResult(payload); callID != "" && out != "" {
				toolResults[callID] = out
			}
			continue
		}
		turn, ok := decodeStepPayload(idx, stepType, payload)
		if !ok {
			continue
		}
		if !turn.Timestamp.IsZero() {
			if sess.CreatedAt.IsZero() || turn.Timestamp.Before(sess.CreatedAt) {
				sess.CreatedAt = turn.Timestamp
			}
			if turn.Timestamp.After(sess.UpdatedAt) {
				sess.UpdatedAt = turn.Timestamp
			}
		}
		sess.Turns = append(sess.Turns, turn)
	}

	if len(toolResults) > 0 {
		for i := range sess.Turns {
			for j := range sess.Turns[i].ToolCalls {
				if out, ok := toolResults[sess.Turns[i].ToolCalls[j].ID]; ok {
					sess.Turns[i].ToolCalls[j].Result = out
				}
			}
		}
	}

	if sum.title != "" {
		sess.Title = sum.title
	}
	if sess.Workspace == "" && sum.workspace != "" {
		sess.Workspace = sum.workspace
	}
	if sess.Title == "" {
		if ann := readAnnotationTitle(agyDir, convID); ann != "" {
			sess.Title = ann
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
		sess.Title = convID
	}
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = sess.UpdatedAt
	}
	return sess, nil
}

// ListSessions discovers all Antigravity conversations under agyDir.
func ListSessions(agyDir, workspaceFilter string) ([]model.Session, error) {
	convDir := filepath.Join(agyDir, "conversations")
	entries, err := os.ReadDir(convDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	summaries := loadSummariesMap(agyDir)
	var out []model.Session
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") || strings.Contains(e.Name(), ".sync-conflict-") {
			continue
		}
		convID := strings.TrimSuffix(e.Name(), ".db")
		sess, err := readSessionWithSummary(agyDir, convID, summaries[convID])
		if err != nil {
			continue
		}
		if len(sess.Turns) == 0 {
			continue
		}
		if workspaceFilter != "" && filepath.Clean(sess.Workspace) != filepath.Clean(workspaceFilter) {
			continue
		}
		out = append(out, *sess)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// FindSession locates an Antigravity conversation by exact ID or unique prefix.
func FindSession(agyDir, idOrPrefix string) (*model.Session, error) {
	sessions, err := ListSessions(agyDir, "")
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
		return nil, fmt.Errorf("ambiguous agy conversation prefix %q (%d matches)", idOrPrefix, len(matches))
	}
	return nil, os.ErrNotExist
}

// DiscoverProjects returns discovered Antigravity workspaces with conversation counts.
func DiscoverProjects(agyDir string) ([]model.ProjectInfo, error) {
	sessions, err := ListSessions(agyDir, "")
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
			p = &model.ProjectInfo{Path: ws}
			byPath[ws] = p
		}
		p.AgyCount++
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

// IsSynthesizedSession reports whether an Antigravity conversation DB was synthesized
// purely by agentsync (contains only step_type 14/15 rows and zero gen_metadata rows).
func IsSynthesizedSession(agyDir, convID string) bool {
	dbPath := ConversationDBPath(agyDir, convID)
	if _, err := os.Stat(dbPath); err != nil {
		return false
	}
	db, err := openSQLite(dbPath, true)
	if err != nil {
		return false
	}
	defer db.Close()

	var totalSteps, otherSteps, genMeta int
	if err := db.QueryRow(`SELECT COUNT(*) FROM steps`).Scan(&totalSteps); err != nil || totalSteps == 0 {
		return false
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM steps WHERE step_type NOT IN (14, 15)`).Scan(&otherSteps); err != nil || otherSteps > 0 {
		return false
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM gen_metadata`).Scan(&genMeta); err == nil && genMeta > 0 {
		return false
	}
	return true
}

// ReplaceSession rewrites an existing Antigravity conversation DB in place (preserving convID).
func ReplaceSession(agyDir, workspace, convID, title string, turns []model.Turn) (string, string, error) {
	if convID != "" {
		dbPath := ConversationDBPath(agyDir, convID)
		_ = os.Remove(dbPath)
		_ = os.Remove(dbPath + "-wal")
		_ = os.Remove(dbPath + "-shm")
		_ = os.Remove(filepath.Join(agyDir, "brain", convID, ".system_generated", "logs", "transcript.jsonl"))
	}
	return CreateOrAppendSession(agyDir, workspace, convID, title, turns)
}

// CreateOrAppendSession synthesizes a native Antigravity SQLite conversation (or appends new turns),
// updates conversation_summaries.db, FTS index, annotations/<id>.pbtxt, transcript.jsonl, and history.jsonl.
func CreateOrAppendSession(agyDir, workspace, convID, title string, turns []model.Turn) (string, string, error) {
	if workspace == "" {
		return "", "", fmt.Errorf("workspace is required")
	}
	if convID == "" {
		convID = uuid.NewString()
	}
	ws := filepath.Clean(workspace)
	wsURI := PathToURI(ws)

	convDir := filepath.Join(agyDir, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		return "", "", err
	}
	dbPath := ConversationDBPath(agyDir, convID)
	existed := false
	if _, err := os.Stat(dbPath); err == nil {
		existed = true
	}

	db, err := openSQLite(dbPath, false)
	if err != nil {
		return "", "", err
	}
	defer db.Close()

	if _, err := db.Exec(convSchema); err != nil {
		return "", "", fmt.Errorf("init conversation db schema: %w", err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		return "", "", fmt.Errorf("set conversation db user_version: %w", err)
	}

	now := time.Now().UTC()
	createdAt := now
	if len(turns) > 0 && !turns[0].Timestamp.IsZero() {
		createdAt = turns[0].Timestamp.UTC()
	}

	var trajID string
	var metaBlob []byte
	if err := db.QueryRow(`SELECT trajectory_id FROM trajectory_meta LIMIT 1`).Scan(&trajID); err != nil || trajID == "" {
		trajID = uuid.NewString()
		if _, err := db.Exec(`INSERT OR REPLACE INTO trajectory_meta (trajectory_id, cascade_id, trajectory_type, source) VALUES (?, ?, 4, 17)`,
			trajID, convID); err != nil {
			return "", "", err
		}
	}
	if err := db.QueryRow(`SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`).Scan(&metaBlob); err != nil || len(metaBlob) == 0 {
		metaBlob = encodeTrajectoryMetadata(convID, wsURI, createdAt)
		if _, err := db.Exec(`INSERT OR REPLACE INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`, metaBlob); err != nil {
			return "", "", err
		}
	}

	var nextIdx int
	_ = db.QueryRow(`SELECT COALESCE(MAX(idx) + 1, 0) FROM steps`).Scan(&nextIdx)

	tx, err := db.Begin()
	if err != nil {
		return "", "", err
	}

	lastUserIdx := -1
	lastUserTime := createdAt
	lastModTime := createdAt
	var userTexts, agentTexts []string

	turnNum := nextIdx / 2
	for _, t := range turns {
		text := t.RenderedText()
		if strings.TrimSpace(text) == "" {
			continue
		}
		ts := t.Timestamp
		if ts.IsZero() {
			ts = now
		}
		if ts.After(lastModTime) {
			lastModTime = ts
		}
		turnID := t.ID
		if turnID == "" {
			turnID = uuid.NewString()
		}

		var stepType int
		var metaBytes, payloadBytes []byte
		if t.Role == model.RoleUser {
			stepType = StepTypeUserInput
			metaBytes = encodeStepMetadata(trajID, convID, turnID, nextIdx, turnNum, StepSourceUserExplicit, ts)
			payloadBytes = encodeUserInputStep(metaBytes, text)
			lastUserIdx = nextIdx
			lastUserTime = ts
			userTexts = append(userTexts, text)
			turnNum++
		} else {
			stepType = StepTypePlannerResponse
			metaBytes = encodeStepMetadata(trajID, convID, turnID, nextIdx, turnNum, StepSourceModel, ts)
			payloadBytes = encodePlannerResponseStep(metaBytes, text, t.Thinking)
			agentTexts = append(agentTexts, text)
		}

		if _, err := tx.Exec(`
			INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format)
			VALUES (?, ?, ?, false, ?, ?, 0)`,
			nextIdx, stepType, StepStatusDone, metaBytes, payloadBytes); err != nil {
			_ = tx.Rollback()
			return "", "", err
		}
		nextIdx++
	}

	if err := tx.Commit(); err != nil {
		return "", "", err
	}

	if title == "" {
		if len(userTexts) > 0 {
			title = firstLineTitle(userTexts[0])
		} else {
			title = convID
		}
	}
	preview := title
	if len(userTexts) > 0 {
		preview = firstLineTitle(userTexts[len(userTexts)-1])
	}

	if lastUserIdx < 0 {
		_ = db.QueryRow(`SELECT COALESCE(MAX(idx), -1) FROM steps WHERE step_type = 14`).Scan(&lastUserIdx)
	}

	// Update conversation_summaries.db (creating it if absent).
	if err := upsertSummary(agyDir, convID, trajID, title, preview, wsURI, nextIdx, lastUserIdx, createdAt, lastModTime, lastUserTime, metaBlob, strings.Join(userTexts, "\n"), strings.Join(agentTexts, "\n")); err != nil {
		return convID, dbPath, fmt.Errorf("update conversation_summaries.db: %w", err)
	}

	// Write annotations/<convID>.pbtxt.
	if err := writeAnnotationTitle(agyDir, convID, title); err != nil {
		return convID, dbPath, err
	}

	// Write readable mirror transcript.jsonl under brain/<convID>/.system_generated/logs/transcript.jsonl.
	_ = writeTranscriptMirror(agyDir, convID, turns, nextIdx-len(turns))

	if !existed {
		_ = appendAgyHistory(agyDir, ws, convID, title, lastUserTime)
	}

	return convID, dbPath, nil
}

// MoveSession updates an Antigravity conversation's workspace across its conversation DB,
// conversation_summaries.db (including FTS and raw_summary), and history.jsonl.
func MoveSession(agyDir, convID, targetWorkspace string) (oldWorkspace string, err error) {
	sess, err := FindSession(agyDir, convID)
	if err != nil {
		return "", err
	}
	convID = sess.ID
	oldWorkspace = sess.Workspace
	targetWorkspace = filepath.Clean(targetWorkspace)
	newURI := PathToURI(targetWorkspace)

	// 1. Update conversations/<id>.db trajectory_metadata_blob.
	dbPath := ConversationDBPath(agyDir, convID)
	db, err := openSQLite(dbPath, false)
	if err != nil {
		return oldWorkspace, err
	}
	var blob []byte
	if err := db.QueryRow(`SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`).Scan(&blob); err == nil && len(blob) > 0 {
		rewritten := rewriteTrajectoryMetadataWorkspace(blob, newURI)
		if _, err := db.Exec(`UPDATE trajectory_metadata_blob SET data = ? WHERE id = 'main'`, rewritten); err != nil {
			_ = db.Close()
			return oldWorkspace, fmt.Errorf("update trajectory_metadata_blob: %w", err)
		}
	} else {
		created := sess.CreatedAt
		if created.IsZero() {
			created = time.Now().UTC()
		}
		if _, err := db.Exec(`INSERT OR REPLACE INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`,
			encodeTrajectoryMetadata(convID, newURI, created)); err != nil {
			_ = db.Close()
			return oldWorkspace, err
		}
	}
	_ = db.Close()

	// 2. Update conversation_summaries.db.
	sumPath := SummariesDBPath(agyDir)
	if _, serr := os.Stat(sumPath); serr == nil {
		sdb, err := openSQLite(sumPath, false)
		if err != nil {
			return oldWorkspace, err
		}
		urisJSON, _ := json.Marshal([]string{newURI})
		var rawSummary []byte
		_ = sdb.QueryRow(`SELECT raw_summary FROM conversation_summaries WHERE conversation_id = ?`, convID).Scan(&rawSummary)
		if len(rawSummary) > 0 {
			rawSummary = rewriteRawSummaryWorkspace(rawSummary, newURI)
			if _, err := sdb.Exec(`UPDATE conversation_summaries SET workspace_uris = ?, raw_summary = ? WHERE conversation_id = ?`,
				string(urisJSON), rawSummary, convID); err != nil {
				_ = sdb.Close()
				return oldWorkspace, fmt.Errorf("update conversation_summaries: %w", err)
			}
		} else {
			if _, err := sdb.Exec(`UPDATE conversation_summaries SET workspace_uris = ? WHERE conversation_id = ?`,
				string(urisJSON), convID); err != nil {
				_ = sdb.Close()
				return oldWorkspace, fmt.Errorf("update conversation_summaries: %w", err)
			}
		}
		// Update FTS table if present.
		if tableExists(sdb, "conversations_fts") {
			_, _ = sdb.Exec(`UPDATE conversations_fts SET workspace = ? WHERE conversation_id = ?`, targetWorkspace, convID)
		}
		_ = sdb.Close()
	}

	// 3. Update history.jsonl.
	_ = updateAgyHistoryWorkspace(agyDir, convID, targetWorkspace)

	return oldWorkspace, nil
}

func upsertSummary(agyDir, convID, trajID, title, preview, wsURI string, stepCount, lastUserIdx int, createdAt, updatedAt, lastUserAt time.Time, metaBlob []byte, userBody, agentBody string) error {
	sumPath := SummariesDBPath(agyDir)
	db, err := openSQLite(sumPath, false)
	if err != nil {
		return err
	}
	defer db.Close()

	if _, err := db.Exec(summariesSchema); err != nil {
		return err
	}
	var uv int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&uv); err == nil && uv == 0 {
		_, _ = db.Exec(`PRAGMA user_version = 3`)
	}

	const sqliteTimeFmt = "2006-01-02 15:04:05.999999999+00:00"
	urisJSON, _ := json.Marshal([]string{wsURI})
	rawSum := encodeRawSummary(title, trajID, convID, wsURI, stepCount, lastUserIdx, createdAt, updatedAt, lastUserAt, metaBlob)

	_, err = db.Exec(`
		INSERT INTO conversation_summaries (
			conversation_id, title, preview, step_count, last_modified_time,
			workspace_uris, status, source, project_id, last_user_input_time,
			last_user_input_step_index, app_data_dir, raw_summary
		) VALUES (?, ?, ?, ?, ?, ?, 'CASCADE_RUN_STATUS_IDLE', '', 'default-cli-project', ?, ?, 'antigravity-cli', ?)
		ON CONFLICT(conversation_id) DO UPDATE SET
			title = excluded.title,
			preview = excluded.preview,
			step_count = excluded.step_count,
			last_modified_time = excluded.last_modified_time,
			workspace_uris = excluded.workspace_uris,
			last_user_input_time = excluded.last_user_input_time,
			last_user_input_step_index = excluded.last_user_input_step_index,
			raw_summary = excluded.raw_summary`,
		convID, title, preview, stepCount, updatedAt.UTC().Format(sqliteTimeFmt),
		string(urisJSON), lastUserAt.UTC().Format(sqliteTimeFmt), lastUserIdx, rawSum)
	if err != nil {
		return err
	}

	if tableExists(db, "conversations_fts") {
		_, _ = db.Exec(`DELETE FROM conversations_fts WHERE conversation_id = ?`, convID)
		_, _ = db.Exec(`
			INSERT INTO conversations_fts (
				conversation_id, chunk_index, chunk_first_step, chunk_last_step,
				last_modified_time, step_count, last_step_created_at, archived,
				user_step_byte_offsets, agent_step_byte_offsets,
				title, workspace, project, user_body, agent_body
			) VALUES (?, 0, 0, ?, ?, ?, ?, 0, '', '', ?, ?, 'default-cli-project', ?, ?)`,
			convID, stepCount-1, updatedAt.UTC().Unix(), stepCount, updatedAt.UTC().Unix(),
			title, URIToPath(wsURI), userBody, agentBody)
	}
	return nil
}

func tableExists(db *sql.DB, name string) bool {
	var found string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&found)
	return err == nil && found == name
}

func loadSummariesMap(agyDir string) map[string]summaryMeta {
	out := make(map[string]summaryMeta)
	sumPath := SummariesDBPath(agyDir)
	if _, err := os.Stat(sumPath); err != nil {
		return out
	}
	db, err := openSQLite(sumPath, true)
	if err != nil {
		return out
	}
	defer db.Close()
	rows, err := db.Query(`SELECT conversation_id, title, workspace_uris FROM conversation_summaries`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, urisJSON string
		if err := rows.Scan(&id, &title, &urisJSON); err != nil {
			continue
		}
		var ws string
		var uris []string
		if json.Unmarshal([]byte(urisJSON), &uris) == nil && len(uris) > 0 {
			ws = URIToPath(uris[0])
		}
		out[id] = summaryMeta{title: title, workspace: ws}
	}
	return out
}

func readSummaryMeta(agyDir, convID string) (title, workspace string) {
	sumPath := SummariesDBPath(agyDir)
	if _, err := os.Stat(sumPath); err != nil {
		return "", ""
	}
	db, err := openSQLite(sumPath, true)
	if err != nil {
		return "", ""
	}
	defer db.Close()
	var urisJSON string
	if err := db.QueryRow(`SELECT title, workspace_uris FROM conversation_summaries WHERE conversation_id = ?`, convID).Scan(&title, &urisJSON); err != nil {
		return "", ""
	}
	var uris []string
	if json.Unmarshal([]byte(urisJSON), &uris) == nil && len(uris) > 0 {
		workspace = URIToPath(uris[0])
	}
	return title, workspace
}

func readAnnotationTitle(agyDir, convID string) string {
	data, err := os.ReadFile(filepath.Join(agyDir, "annotations", convID+".pbtxt"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "title:") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "title:"))
			var unq string
			if json.Unmarshal([]byte(raw), &unq) == nil {
				return unq
			}
			return strings.Trim(raw, `"`)
		}
	}
	return ""
}

func writeAnnotationTitle(agyDir, convID, title string) error {
	dir := filepath.Join(agyDir, "annotations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	quoted, _ := json.Marshal(title)
	return os.WriteFile(filepath.Join(dir, convID+".pbtxt"), []byte("title:"+string(quoted)), 0o644)
}

func writeTranscriptMirror(agyDir, convID string, turns []model.Turn, startIdx int) error {
	if startIdx < 0 {
		startIdx = 0
	}
	logDir := filepath.Join(agyDir, "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(logDir, "transcript.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for i, t := range turns {
		ts := t.Timestamp
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		rec := map[string]any{
			"step_index": startIdx + i,
			"status":     "DONE",
			"created_at": ts.UTC().Format(time.RFC3339),
			"content":    t.RenderedText(),
		}
		if t.Role == model.RoleUser {
			rec["source"] = "USER_EXPLICIT"
			rec["type"] = "USER_INPUT"
		} else {
			rec["source"] = "MODEL"
			rec["type"] = "PLANNER_RESPONSE"
		}
		line, _ := json.Marshal(rec)
		_, _ = f.Write(append(line, '\n'))
	}
	return nil
}

func appendAgyHistory(agyDir, workspace, convID, display string, ts time.Time) error {
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	line, _ := json.Marshal(map[string]any{
		"display":        display,
		"timestamp":      ts.UnixMilli(),
		"workspace":      workspace,
		"conversationId": convID,
	})
	f, err := os.OpenFile(filepath.Join(agyDir, "history.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func updateAgyHistoryWorkspace(agyDir, convID, newWorkspace string) error {
	histPath := filepath.Join(agyDir, "history.jsonl")
	src, err := os.Open(histPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer src.Close()

	tmpPath := histPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	r := bufio.NewReaderSize(src, 128*1024)
	w := bufio.NewWriterSize(dst, 128*1024)
	for {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var obj map[string]any
				if json.Unmarshal(trimmed, &obj) == nil {
					if cid, _ := obj["conversationId"].(string); cid == convID {
						obj["workspace"] = newWorkspace
						if rewritten, merr := json.Marshal(obj); merr == nil {
							trimmed = rewritten
						}
					}
				}
				_, _ = w.Write(trimmed)
				_ = w.WriteByte('\n')
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = dst.Close()
			_ = os.Remove(tmpPath)
			return rerr
		}
	}
	if err := w.Flush(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, histPath)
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
