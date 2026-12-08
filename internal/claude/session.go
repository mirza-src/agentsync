package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/mirza-src/agentsync/internal/model"
)

type rawRecord struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype,omitempty"`
	UUID        string          `json:"uuid,omitempty"`
	ParentUUID  *string         `json:"parentUuid,omitempty"`
	SessionID   string          `json:"sessionId,omitempty"`
	CWD         string          `json:"cwd,omitempty"`
	Timestamp   string          `json:"timestamp,omitempty"`
	IsSidechain bool            `json:"isSidechain,omitempty"`
	IsMeta      bool            `json:"isMeta,omitempty"`
	LeafUUID    string          `json:"leafUuid,omitempty"`
	Title       string          `json:"customTitle,omitempty"`
	Summary     string          `json:"summary,omitempty"`
	Message     json.RawMessage `json:"message,omitempty"`
}

type rawMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
}

type historyEntry struct {
	Display        string         `json:"display"`
	PastedContents map[string]any `json:"pastedContents"`
	Timestamp      int64          `json:"timestamp"`
	Project        string         `json:"project"`
	SessionID      string         `json:"sessionId"`
}

// ReadSession parses a Claude Code .jsonl session file into a canonical model.Session.
func ReadSession(jsonlPath string) (*model.Session, error) {
	f, err := os.Open(jsonlPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	sessID := strings.TrimSuffix(filepath.Base(jsonlPath), ".jsonl")
	sess := &model.Session{
		Source:   model.SourceClaude,
		ID:       sessID,
		FilePath: jsonlPath,
	}

	r := bufio.NewReaderSize(f, 256*1024)
	turnIdx := 0
	var customTitle string

	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimSpace(line)
			if len(line) > 0 {
				var rec rawRecord
				if jerr := json.Unmarshal(line, &rec); jerr == nil {
					if rec.SessionID != "" {
						sess.ID = rec.SessionID
					}
					if rec.CWD != "" && sess.Workspace == "" {
						sess.Workspace = filepath.Clean(rec.CWD)
					}
					if rec.Title != "" {
						customTitle = rec.Title
					}
					if rec.Type == "summary" && rec.Summary != "" && customTitle == "" {
						customTitle = rec.Summary
					}
					if rec.UUID != "" && (rec.Type == "user" || rec.Type == "assistant" || rec.Type == "system" || rec.Type == "attachment") {
						sess.LastUUID = rec.UUID
					}
					if rec.Type == "last-prompt" && rec.LeafUUID != "" {
						sess.LastUUID = rec.LeafUUID
					}
					ts := parseTime(rec.Timestamp)
					if !ts.IsZero() {
						if sess.CreatedAt.IsZero() || ts.Before(sess.CreatedAt) {
							sess.CreatedAt = ts
						}
						if ts.After(sess.UpdatedAt) {
							sess.UpdatedAt = ts
						}
					}

					if !rec.IsSidechain && !rec.IsMeta && (rec.Type == "user" || rec.Type == "assistant") && len(rec.Message) > 0 {
						turn, toolResults, ok := extractTurn(rec, ts, turnIdx)
						if len(toolResults) > 0 && len(sess.Turns) > 0 {
							attachToolResults(sess.Turns, toolResults)
						}
						if ok {
							sess.Turns = append(sess.Turns, turn)
							turnIdx++
						}
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}

	if sess.UpdatedAt.IsZero() {
		sess.UpdatedAt = info.ModTime()
	}
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = sess.UpdatedAt
	}

	if customTitle != "" {
		sess.Title = customTitle
	} else {
		for _, t := range sess.Turns {
			if t.Role == model.RoleUser && strings.TrimSpace(t.Content) != "" {
				sess.Title = summarizeTitle(t.Content)
				break
			}
		}
	}
	if sess.Title == "" {
		sess.Title = sess.ID
	}

	return sess, nil
}

func extractTurn(rec rawRecord, ts time.Time, idx int) (model.Turn, map[string]string, bool) {
	var msg rawMessage
	if err := json.Unmarshal(rec.Message, &msg); err != nil {
		return model.Turn{}, nil, false
	}

	role := model.RoleUser
	if rec.Type == "assistant" || msg.Role == "assistant" {
		role = model.RoleAssistant
	}

	var textParts []string
	var thinkingParts []string
	var toolCalls []model.ToolCall
	var toolResults map[string]string

	// Content may be a JSON string or an array of blocks.
	var strContent string
	if err := json.Unmarshal(msg.Content, &strContent); err == nil {
		strContent = strings.TrimSpace(strContent)
		if strContent != "" && !isNoiseUserText(strContent) {
			textParts = append(textParts, strContent)
		}
	} else {
		var blocks []contentBlock
		if err := json.Unmarshal(msg.Content, &blocks); err == nil {
			for _, b := range blocks {
				switch b.Type {
				case "text":
					s := strings.TrimSpace(b.Text)
					if s != "" && (role == model.RoleAssistant || !isNoiseUserText(s)) {
						textParts = append(textParts, s)
					}
				case "thinking":
					if s := strings.TrimSpace(b.Thinking); s != "" {
						thinkingParts = append(thinkingParts, s)
					}
				case "tool_use":
					var args map[string]any
					if len(b.Input) > 0 {
						_ = json.Unmarshal(b.Input, &args)
					}
					if tc, ok := model.NormalizeToolCall(b.ID, b.Name, args); ok {
						toolCalls = append(toolCalls, tc)
					}
				case "tool_result":
					if b.ToolUseID != "" {
						if res := extractToolResultText(b.Content); res != "" {
							if toolResults == nil {
								toolResults = make(map[string]string)
							}
							toolResults[b.ToolUseID] = res
						}
					}
				}
			}
		}
	}

	if len(textParts) == 0 && len(toolCalls) == 0 {
		return model.Turn{}, toolResults, false
	}

	return model.Turn{
		ID:          rec.UUID,
		Role:        role,
		Content:     strings.Join(textParts, "\n\n"),
		Thinking:    strings.Join(thinkingParts, "\n\n"),
		ToolCalls:   toolCalls,
		Timestamp:   ts,
		SourceIndex: idx,
	}, toolResults, true
}

func extractToolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if t := strings.TrimSpace(b.Text); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func attachToolResults(turns []model.Turn, results map[string]string) {
	// Search backwards since tool_result immediately follows its assistant tool_use turn.
	for i := len(turns) - 1; i >= 0 && len(results) > 0; i-- {
		if turns[i].Role != model.RoleAssistant || len(turns[i].ToolCalls) == 0 {
			continue
		}
		matched := false
		for j := range turns[i].ToolCalls {
			id := turns[i].ToolCalls[j].ID
			if res, ok := results[id]; ok {
				turns[i].ToolCalls[j].Result = res
				delete(results, id)
				matched = true
			}
		}
		if matched {
			break
		}
	}
}

func isNoiseUserText(s string) bool {
	return strings.HasPrefix(s, "<local-command-") ||
		strings.HasPrefix(s, "<command-name>") ||
		strings.HasPrefix(s, "<command-message>") ||
		strings.HasPrefix(s, "<task-notification>") ||
		strings.HasPrefix(s, "<system-reminder>")
}

func sanitizeToolUseID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		var sb strings.Builder
		for i := 0; i < len(raw); i++ {
			c := raw[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
				sb.WriteByte(c)
			} else {
				sb.WriteByte('_')
			}
		}
		if s := sb.String(); s != "" {
			if len(s) > 64 {
				s = s[:64]
			}
			return s
		}
	}
	return "toolu_as_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
}

// buildClaudeToolUseResult constructs Claude Code's native toolUseResult metadata object
// so its TUI renders collapsed line counts (Read), colored diffs (Edit), Write summaries,
// and Bash stdout previews identically to native sessions.
func buildClaudeToolUseResult(toolName string, input map[string]any, resultText string) map[string]any {
	strArg := func(k string) string {
		if v, ok := input[k]; ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
		return ""
	}
	intArg := func(k string, def int) int {
		if v, ok := input[k]; ok {
			switch n := v.(type) {
			case int:
				return n
			case int64:
				return int(n)
			case float64:
				return int(n)
			}
		}
		return def
	}

	switch toolName {
	case "Bash":
		stdout := cleanBashOutput(resultText)
		return map[string]any{
			"stdout":           stdout,
			"stderr":           "",
			"interrupted":      false,
			"isImage":          false,
			"noOutputExpected": strings.TrimSpace(stdout) == "",
		}

	case "Read":
		fp := strArg("file_path")
		content := cleanReadOutput(resultText)
		startLine := intArg("offset", 1)
		if startLine < 1 {
			startLine = 1
		}
		numLines := 0
		if content != "" {
			numLines = strings.Count(content, "\n") + 1
		}
		totalLines := startLine + numLines - 1
		if totalLines < numLines {
			totalLines = numLines
		}
		return map[string]any{
			"type": "text",
			"file": map[string]any{
				"filePath":   fp,
				"content":    content,
				"numLines":   numLines,
				"startLine":  startLine,
				"totalLines": totalLines,
			},
		}

	case "Edit":
		fp := strArg("file_path")
		oldStr := strArg("old_string")
		newStr := strArg("new_string")
		replaceAll, _ := input["replace_all"].(bool)
		return map[string]any{
			"filePath":        fp,
			"oldString":       oldStr,
			"newString":       newStr,
			"originalFile":    oldStr,
			"structuredPatch": buildStructuredPatch(oldStr, newStr),
			"userModified":    false,
			"replaceAll":      replaceAll,
		}

	case "Write":
		fp := strArg("file_path")
		content := strArg("content")
		return map[string]any{
			"type":            "create",
			"filePath":        fp,
			"content":         content,
			"originalFile":    nil,
			"structuredPatch": []any{},
			"userModified":    false,
		}

	case "Glob":
		files := splitNonEmptyLines(strings.TrimSpace(resultText))
		if files == nil {
			files = []string{}
		}
		return map[string]any{
			"filenames":  files,
			"durationMs": 0,
			"numFiles":   len(files),
			"truncated":  false,
		}

	case "Grep":
		content := strings.TrimSpace(resultText)
		numLines := 0
		if content != "" {
			numLines = strings.Count(content, "\n") + 1
		}
		return map[string]any{
			"mode":      "content",
			"numFiles":  0,
			"filenames": []string{},
			"content":   content,
			"numLines":  numLines,
		}

	case "WebSearch":
		return map[string]any{
			"query":           strArg("query"),
			"results":         []any{},
			"durationSeconds": 0,
		}

	case "WebFetch":
		res := strings.TrimSpace(resultText)
		return map[string]any{
			"bytes":      len(res),
			"code":       200,
			"codeText":   "OK",
			"result":     res,
			"durationMs": 0,
			"url":        strArg("url"),
		}

	case "Agent":
		res := strings.TrimSpace(resultText)
		return map[string]any{
			"status":            "completed",
			"prompt":            strArg("prompt"),
			"content":           []map[string]any{{"type": "text", "text": res}},
			"totalDurationMs":   0,
			"totalTokens":       0,
			"totalToolUseCount": 0,
		}
	}
	return nil
}

func cleanBashOutput(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "Command output:\n"); idx >= 0 {
		return strings.TrimSpace(s[idx+len("Command output:\n"):])
	}
	return s
}

func cleanReadOutput(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "Showing lines ") {
		if idx := strings.IndexByte(s, '\n'); idx >= 0 {
			return s[idx+1:]
		}
	}
	return s
}

func buildStructuredPatch(oldStr, newStr string) []map[string]any {
	if oldStr == "" && newStr == "" {
		return []map[string]any{}
	}
	oldLines := splitNonEmptyLines(oldStr)
	newLines := splitNonEmptyLines(newStr)

	// Find common leading and trailing context lines so diffs show clean +/- hunks.
	lead := 0
	for lead < len(oldLines) && lead < len(newLines) && oldLines[lead] == newLines[lead] {
		lead++
	}
	trail := 0
	for trail < len(oldLines)-lead && trail < len(newLines)-lead &&
		oldLines[len(oldLines)-1-trail] == newLines[len(newLines)-1-trail] {
		trail++
	}

	var diffLines []string
	for i := 0; i < lead; i++ {
		diffLines = append(diffLines, " "+oldLines[i])
	}
	for i := lead; i < len(oldLines)-trail; i++ {
		diffLines = append(diffLines, "-"+oldLines[i])
	}
	for i := lead; i < len(newLines)-trail; i++ {
		diffLines = append(diffLines, "+"+newLines[i])
	}
	for i := len(oldLines) - trail; i < len(oldLines); i++ {
		diffLines = append(diffLines, " "+oldLines[i])
	}
	return []map[string]any{
		{
			"oldStart": 1,
			"oldLines": len(oldLines),
			"newStart": 1,
			"newLines": len(newLines),
			"lines":    diffLines,
		},
	}
}

func splitNonEmptyLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func summarizeTitle(s string) string {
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

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

// ListSessions discovers all Claude Code sessions under ~/.claude/projects.
// If workspaceFilter is non-empty, only sessions matching that workspace are returned.
func ListSessions(claudeDir, workspaceFilter string) ([]model.Session, error) {
	projectsDir := filepath.Join(claudeDir, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	historyWorkspaces := loadHistoryProjectMap(claudeDir)
	var sessions []model.Session

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirPath := filepath.Join(projectsDir, e.Name())
		files, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			// Skip syncthing conflict copies or agent sub-transcripts.
			if strings.Contains(f.Name(), ".sync-conflict-") || strings.HasPrefix(f.Name(), "agent-") {
				continue
			}
			full := filepath.Join(dirPath, f.Name())
			sess, err := ReadSession(full)
			if err != nil {
				continue
			}
			if sess.Workspace == "" {
				if ws, ok := historyWorkspaces[sess.ID]; ok {
					sess.Workspace = ws
				}
			}
			if len(sess.Turns) == 0 {
				continue
			}
			if workspaceFilter != "" && filepath.Clean(sess.Workspace) != filepath.Clean(workspaceFilter) {
				continue
			}
			sessions = append(sessions, *sess)
		}
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
	})
	return sessions, nil
}

// FindSession locates a single Claude session by ID (exact or unique prefix).
func FindSession(claudeDir, idOrPrefix string) (*model.Session, error) {
	sessions, err := ListSessions(claudeDir, "")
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
		return nil, fmt.Errorf("ambiguous Claude session prefix %q (%d matches)", idOrPrefix, len(matches))
	}
	return nil, os.ErrNotExist
}

// DiscoverProjects returns discovered Claude projects with session counts and memory info.
func DiscoverProjects(claudeDir string) ([]model.ProjectInfo, error) {
	sessions, err := ListSessions(claudeDir, "")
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
		p.ClaudeCount++
		if s.UpdatedAt.After(p.LastModified) {
			p.LastModified = s.UpdatedAt
		}
	}

	// Also check memory directories for projects.
	for ws, p := range byPath {
		if _, err := os.Stat(filepath.Join(MemoryDir(claudeDir, ws), "MEMORY.md")); err == nil {
			p.HasMemory = true
		}
		if _, err := os.Stat(filepath.Join(ws, ".claude", "skills")); err == nil {
			p.HasSkills = true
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

// IsSynthesizedSession reports whether a Claude JSONL session was synthesized purely by
// agentsync (at least one assistant turn and every assistant turn has model "agentsync-imported").
func IsSynthesizedSession(claudeDir, workspace, sessionID string) bool {
	path := SessionPath(claudeDir, workspace, sessionID)
	if _, err := os.Stat(path); err != nil {
		if s, ferr := FindSession(claudeDir, sessionID); ferr == nil && s != nil && s.FilePath != "" {
			path = s.FilePath
		} else {
			return false
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 256*1024)
	assistants := 0
	for {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimSpace(line)
			if len(line) > 0 {
				var rec struct {
					Type    string `json:"type"`
					Message struct {
						Model string `json:"model"`
					} `json:"message"`
				}
				if json.Unmarshal(line, &rec) == nil && rec.Type == "assistant" {
					assistants++
					if rec.Message.Model != "agentsync-imported" {
						return false
					}
				}
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return false
		}
	}
	return assistants > 0
}

// ReplaceSession rewrites an existing Claude session file in place (preserving sessionID).
func ReplaceSession(claudeDir, workspace, sessionID, title string, turns []model.Turn) (string, string, error) {
	if sessionID != "" {
		_ = os.Remove(SessionPath(claudeDir, workspace, sessionID))
	}
	return CreateOrAppendSession(claudeDir, workspace, sessionID, title, turns, "")
}

// CreateOrAppendSession creates a new Claude session JSONL file or appends turns to an existing one.
func CreateOrAppendSession(claudeDir, workspace, sessionID, title string, turns []model.Turn, parentUUID string) (leafUUID string, jsonlPath string, err error) {
	if workspace == "" {
		return "", "", fmt.Errorf("workspace is required")
	}
	if sessionID == "" {
		sessionID = uuid.NewString()
	}
	ws := filepath.Clean(workspace)
	dir := ProjectDir(claudeDir, ws)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	jsonlPath = filepath.Join(dir, sessionID+".jsonl")

	existed := false
	if _, statErr := os.Stat(jsonlPath); statErr == nil {
		existed = true
		if parentUUID == "" {
			if existing, rerr := ReadSession(jsonlPath); rerr == nil {
				parentUUID = existing.LastUUID
			}
		}
	}

	var buf bytes.Buffer
	if !existed {
		modeLine, _ := json.Marshal(map[string]any{
			"type":      "mode",
			"mode":      "normal",
			"sessionId": sessionID,
		})
		buf.Write(modeLine)
		buf.WriteByte('\n')
		if title != "" {
			titleLine, _ := json.Marshal(map[string]any{
				"type":        "custom-title",
				"customTitle": title,
				"sessionId":   sessionID,
			})
			buf.Write(titleLine)
			buf.WriteByte('\n')
		}
	}

	prev := parentUUID
	usedToolIDs := make(map[string]bool)
	for _, t := range turns {
		text := t.RenderedText()
		ts := t.Timestamp
		if ts.IsZero() {
			ts = time.Now().UTC()
		}

		if t.Role == model.RoleUser {
			if text == "" {
				continue
			}
			entryUUID := uuid.NewString()
			var parentPtr *string
			if prev != "" {
				p := prev
				parentPtr = &p
			}
			rec := map[string]any{
				"parentUuid":  parentPtr,
				"isSidechain": false,
				"type":        "user",
				"message": map[string]any{
					"role":    "user",
					"content": text,
				},
				"uuid":       entryUUID,
				"timestamp":  ts.UTC().Format(time.RFC3339Nano),
				"userType":   "external",
				"entrypoint": "cli",
				"cwd":        ws,
				"sessionId":  sessionID,
				"version":    "2.1.332",
			}
			line, merr := json.Marshal(rec)
			if merr != nil {
				return "", "", merr
			}
			buf.Write(line)
			buf.WriteByte('\n')
			prev = entryUUID
			continue
		}

		// Assistant turn: build structured text + native tool_use blocks.
		var blocks []map[string]any
		if text != "" {
			blocks = append(blocks, map[string]any{
				"type": "text",
				"text": text,
			})
		}
		type pendingToolResult struct {
			block  map[string]any
			uiMeta map[string]any
		}
		var toolResults []pendingToolResult
		for _, tc := range t.ToolCalls {
			toolName, toolInput := tc.ToClaude()
			if toolName == "" {
				continue
			}
			callID := sanitizeToolUseID(tc.ID)
			if !strings.HasPrefix(callID, "toolu_") || usedToolIDs[callID] {
				callID = "toolu_as_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
			}
			usedToolIDs[callID] = true
			blocks = append(blocks, map[string]any{
				"type":  "tool_use",
				"id":    callID,
				"name":  toolName,
				"input": toolInput,
			})
			resText := tc.ResultText()
			toolResults = append(toolResults, pendingToolResult{
				block: map[string]any{
					"type":        "tool_result",
					"tool_use_id": callID,
					"content":     resText,
				},
				uiMeta: buildClaudeToolUseResult(toolName, toolInput, resText),
			})
		}
		if len(blocks) == 0 {
			continue
		}

		entryUUID := uuid.NewString()
		var parentPtr *string
		if prev != "" {
			p := prev
			parentPtr = &p
		}
		stopReason := "end_turn"
		if len(toolResults) > 0 {
			stopReason = "tool_use"
		}
		rec := map[string]any{
			"parentUuid":  parentPtr,
			"isSidechain": false,
			"type":        "assistant",
			"message": map[string]any{
				"id":          "msg_agentsync_" + entryUUID[:8],
				"type":        "message",
				"role":        "assistant",
				"model":       "agentsync-imported",
				"content":     blocks,
				"stop_reason": stopReason,
			},
			"uuid":       entryUUID,
			"timestamp":  ts.UTC().Format(time.RFC3339Nano),
			"userType":   "external",
			"entrypoint": "cli",
			"cwd":        ws,
			"sessionId":  sessionID,
			"version":    "2.1.332",
		}
		line, merr := json.Marshal(rec)
		if merr != nil {
			return "", "", merr
		}
		buf.Write(line)
		buf.WriteByte('\n')
		prev = entryUUID

		// Emit one user tool_result record per tool_use (chained via parentUuid) with
		// Claude Code's native toolUseResult + sourceToolAssistantUUID metadata so the
		// TUI renders Read line counts, colored Edit diffs, Write summaries, and Bash previews.
		for ri, tr := range toolResults {
			resUUID := uuid.NewString()
			p := prev
			resRec := map[string]any{
				"parentUuid":              &p,
				"isSidechain":             false,
				"type":                    "user",
				"sourceToolAssistantUUID": entryUUID,
				"message": map[string]any{
					"role":    "user",
					"content": []map[string]any{tr.block},
				},
				"uuid":       resUUID,
				"timestamp":  ts.Add(time.Duration(ri+1) * time.Millisecond).UTC().Format(time.RFC3339Nano),
				"userType":   "external",
				"entrypoint": "cli",
				"cwd":        ws,
				"sessionId":  sessionID,
				"version":    "2.1.332",
			}
			if tr.uiMeta != nil {
				resRec["toolUseResult"] = tr.uiMeta
			}
			rline, merr := json.Marshal(resRec)
			if merr != nil {
				return "", "", merr
			}
			buf.Write(rline)
			buf.WriteByte('\n')
			prev = resUUID
		}
	}

	if prev != "" {
		lp, _ := json.Marshal(map[string]any{
			"type":      "last-prompt",
			"leafUuid":  prev,
			"sessionId": sessionID,
		})
		buf.Write(lp)
		buf.WriteByte('\n')
	}

	f, err := os.OpenFile(jsonlPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return "", "", err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return "", "", err
	}
	if err := f.Close(); err != nil {
		return "", "", err
	}

	if !existed {
		display := title
		if display == "" && len(turns) > 0 {
			display = summarizeTitle(turns[0].Content)
		}
		_ = appendHistory(claudeDir, historyEntry{
			Display:        display,
			PastedContents: map[string]any{},
			Timestamp:      time.Now().UnixMilli(),
			Project:        ws,
			SessionID:      sessionID,
		})
	}

	return prev, jsonlPath, nil
}

// MoveSession moves a Claude Code session to targetWorkspace, rewriting cwd in its JSONL and history.jsonl.
func MoveSession(claudeDir, sessionID, targetWorkspace string) (oldWorkspace string, newPath string, err error) {
	sess, err := FindSession(claudeDir, sessionID)
	if err != nil {
		return "", "", err
	}
	oldWorkspace = sess.Workspace
	oldPath := sess.FilePath
	targetWorkspace = filepath.Clean(targetWorkspace)

	dstDir := ProjectDir(claudeDir, targetWorkspace)
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return "", "", err
	}
	newPath = filepath.Join(dstDir, sess.ID+".jsonl")

	// Rewrite cwd fields line-by-line without altering unknown fields.
	src, err := os.Open(oldPath)
	if err != nil {
		return "", "", err
	}
	defer src.Close()

	tmpPath := newPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", "", err
	}

	r := bufio.NewReaderSize(src, 256*1024)
	w := bufio.NewWriterSize(dst, 256*1024)
	for {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var obj map[string]any
				if jerr := json.Unmarshal(trimmed, &obj); jerr == nil {
					if _, hasCWD := obj["cwd"]; hasCWD {
						obj["cwd"] = targetWorkspace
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
			return "", "", rerr
		}
	}
	if err := w.Flush(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return "", "", err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", err
	}
	if err := os.Rename(tmpPath, newPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", err
	}

	if oldPath != newPath {
		_ = os.Remove(oldPath)
		// Move companion subagent directory if present.
		oldSubDir := strings.TrimSuffix(oldPath, ".jsonl")
		newSubDir := strings.TrimSuffix(newPath, ".jsonl")
		if fi, serr := os.Stat(oldSubDir); serr == nil && fi.IsDir() {
			_ = os.Rename(oldSubDir, newSubDir)
		}
	}

	if err := updateHistoryProject(claudeDir, sess.ID, targetWorkspace); err != nil {
		return oldWorkspace, newPath, fmt.Errorf("moved session file, failed updating history.jsonl: %w", err)
	}
	return oldWorkspace, newPath, nil
}

func loadHistoryProjectMap(claudeDir string) map[string]string {
	out := make(map[string]string)
	f, err := os.Open(filepath.Join(claudeDir, "history.jsonl"))
	if err != nil {
		return out
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 128*1024)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var e historyEntry
			if json.Unmarshal(bytes.TrimSpace(line), &e) == nil && e.SessionID != "" && e.Project != "" {
				out[e.SessionID] = filepath.Clean(e.Project)
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

func appendHistory(claudeDir string, e historyEntry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(claudeDir, "history.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func updateHistoryProject(claudeDir, sessionID, newProject string) error {
	histPath := filepath.Join(claudeDir, "history.jsonl")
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
					if sid, _ := obj["sessionId"].(string); sid == sessionID {
						obj["project"] = newProject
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
