package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mirza-src/agentsync/internal/claude"
	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
	"github.com/mirza-src/agentsync/internal/provider"
	"github.com/mirza-src/agentsync/internal/state"
)

const HookKey = "agentsync"

type Input struct {
	ConversationID        string   `json:"conversationId"`
	WorkspacePaths        []string `json:"workspacePaths"`
	TranscriptPath        string   `json:"transcriptPath"`
	ArtifactDirectoryPath string   `json:"artifactDirectoryPath"`
	ModelName             string   `json:"modelName"`
	LastUserInput         string   `json:"lastUserInput"`
	HookEventName         string   `json:"hookEventName"`
	CWD                   string   `json:"cwd"`
}

type SystemMessagePayload struct {
	SystemMessage string `json:"systemMessage"`
}

type InjectStep struct {
	SystemMessage *SystemMessagePayload `json:"systemMessage,omitempty"`
}

type Output struct {
	InjectSteps []InjectStep `json:"injectSteps,omitempty"`
}

func HooksFilePath(cfg config.Config) string {
	return filepath.Join(cfg.AgyConfigDir, "hooks.json")
}

// Install adds or updates the agentsync hook entries in ~/.gemini/config/hooks.json
// while preserving any other user-configured hooks.
func Install(cfg config.Config, binaryPath string) (string, error) {
	if binaryPath == "" {
		exe, err := os.Executable()
		if err != nil {
			binaryPath = "agentsync"
		} else {
			binaryPath = exe
		}
	}
	path := HooksFilePath(cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, err
	}

	root := make(map[string]any)
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return path, fmt.Errorf("parse existing %s: %w", path, err)
		}
	}

	root[HookKey] = map[string]any{
		"enabled": true,
		"SessionStart": []map[string]any{
			{"type": "command", "command": fmt.Sprintf("%q hook session-start", binaryPath), "timeout": 15},
		},
		"PreInvocation": []map[string]any{
			{"type": "command", "command": fmt.Sprintf("%q hook pre-invocation", binaryPath), "timeout": 15},
		},
		"Stop": []map[string]any{
			{"type": "command", "command": fmt.Sprintf("%q hook stop", binaryPath), "timeout": 20},
		},
	}

	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return path, err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return path, err
	}
	return path, os.Rename(tmp, path)
}

// Uninstall removes the agentsync hook entries from ~/.gemini/config/hooks.json.
func Uninstall(cfg config.Config) (string, error) {
	path := HooksFilePath(cfg)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return path, nil
		}
		return path, err
	}
	root := make(map[string]any)
	if err := json.Unmarshal(data, &root); err != nil {
		return path, err
	}
	delete(root, HookKey)
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return path, err
	}
	out = append(out, '\n')
	return path, os.WriteFile(path, out, 0o644)
}

func IsInstalled(cfg config.Config) bool {
	data, err := os.ReadFile(HooksFilePath(cfg))
	if err != nil {
		return false
	}
	root := make(map[string]any)
	if json.Unmarshal(data, &root) != nil {
		return false
	}
	_, ok := root[HookKey]
	return ok
}

func ReadInput(r io.Reader) (Input, error) {
	var in Input
	data, err := io.ReadAll(r)
	if err != nil {
		return in, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return in, nil
	}
	err = json.Unmarshal(data, &in)
	return in, err
}

// HandleSessionStart injects shared Claude project memory (if present) and any queued
// hook-mode Claude session handoff context for this conversation or workspace.
func HandleSessionStart(cfg config.Config, reg *provider.Registry, st *state.Store, in Input) Output {
	var out Output
	ws := resolveWorkspace(in)
	if ws == "" {
		return out
	}
	rules, enabled := cfg.RulesForProject(ws)
	if !enabled || !reg.AllowsDirection(rules, model.SourceClaude, model.SourceAgy) {
		return out
	}

	// 1. Inject Claude project MEMORY.md if available and memories sync is enabled.
	if cfg.SyncMemories {
		memDir := claude.MemoryDir(cfg.ClaudeDir, ws)
		memFile := filepath.Join(memDir, "MEMORY.md")
		if data, err := os.ReadFile(memFile); err == nil {
			content := strings.TrimSpace(string(data))
			if content != "" {
				msg := fmt.Sprintf("[agentsync] Shared project memory from %s:\n\n%s\n\nTopic memory files live in %s.", memFile, content, memDir)
				out.InjectSteps = append(out.InjectSteps, InjectStep{
					SystemMessage: &SystemMessagePayload{SystemMessage: msg},
				})
			}
		}
	}

	// 2. If hooks session engine is active and a handoff exists for this conversation or workspace, inject it.
	if cfg.SyncSessions && st != nil {
		if link, err := st.GetLinkByAgyID(in.ConversationID); err == nil && link != nil && link.Engine == string(model.EngineHooks) {
			if msg := buildDeltaContext(cfg, st, link); msg != "" {
				out.InjectSteps = append(out.InjectSteps, InjectStep{
					SystemMessage: &SystemMessagePayload{SystemMessage: msg},
				})
			}
		} else if cfg.SessionEngineForProject(ws) == model.EngineHooks {
			if handoff := consumePendingWorkspaceHandoff(cfg.StateDir, ws); handoff != "" {
				out.InjectSteps = append(out.InjectSteps, InjectStep{
					SystemMessage: &SystemMessagePayload{SystemMessage: handoff},
				})
			}
		}
	}

	return out
}

// HandlePreInvocation checks if a linked Claude session has new turns since the last sync
// and injects the delta into agy before model invocation.
func HandlePreInvocation(cfg config.Config, reg *provider.Registry, st *state.Store, in Input) Output {
	var out Output
	if !cfg.SyncSessions || st == nil || in.ConversationID == "" {
		return out
	}
	link, err := st.GetLinkByAgyID(in.ConversationID)
	if err != nil || link == nil {
		return out
	}
	ws := link.Workspace
	if ws == "" {
		ws = resolveWorkspace(in)
	}
	rules, enabled := cfg.RulesForProject(ws)
	if !enabled || !reg.AllowsDirection(rules, model.SourceClaude, model.SourceAgy) {
		return out
	}
	if msg := buildDeltaContext(cfg, st, link); msg != "" {
		out.InjectSteps = append(out.InjectSteps, InjectStep{
			SystemMessage: &SystemMessagePayload{SystemMessage: msg},
		})
	}
	return out
}

func buildDeltaContext(cfg config.Config, st *state.Store, link *state.SessionLink) string {
	claudeID := link.IDFor(model.SourceClaude)
	csess, err := claude.FindSession(cfg.ClaudeDir, claudeID)
	if err != nil || csess == nil {
		return ""
	}
	synced := link.TurnsSyncedFor(model.SourceClaude)
	if len(csess.Turns) <= synced {
		return ""
	}
	delta := csess.Turns[synced:]
	var sb strings.Builder
	fmt.Fprintf(&sb, "[agentsync] New turns synced from Claude Code session %s (%s):\n\n", csess.ID, csess.Title)
	for _, t := range delta {
		text := t.RenderedText()
		if text == "" {
			continue
		}
		if len(text) > 4000 {
			text = text[:4000] + "\n...[truncated]"
		}
		fmt.Fprintf(&sb, "### %s\n%s\n\n", strings.ToUpper(string(t.Role)), text)
	}
	link.SetTurnsSyncedFor(model.SourceClaude, len(csess.Turns))
	link.SetCursorFor(model.SourceClaude, csess.LastUUID)
	_ = st.UpsertLink(*link)
	return sb.String()
}

// WriteWorkspaceHandoff writes a hook-mode handoff markdown file for a workspace so
// the next agy session opened in that directory automatically receives the context.
func WriteWorkspaceHandoff(stateDir, workspace string, sess model.Session) (string, error) {
	dir := filepath.Join(stateDir, "handoffs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := claude.EncodeProjectPath(workspace) + ".md"
	path := filepath.Join(dir, name)
	var sb strings.Builder
	fmt.Fprintf(&sb, "[agentsync] Synced Claude Code session %s (%s) for %s:\n\n", sess.ID, sess.Title, workspace)
	start := 0
	if len(sess.Turns) > 40 {
		start = len(sess.Turns) - 40
		fmt.Fprintf(&sb, "(Showing latest 40 of %d turns)\n\n", len(sess.Turns))
	}
	for _, t := range sess.Turns[start:] {
		text := t.RenderedText()
		if text == "" {
			continue
		}
		if len(text) > 3000 {
			text = text[:3000] + "\n...[truncated]"
		}
		fmt.Fprintf(&sb, "### %s\n%s\n\n", strings.ToUpper(string(t.Role)), text)
	}
	return path, os.WriteFile(path, []byte(sb.String()), 0o644)
}

func consumePendingWorkspaceHandoff(stateDir, workspace string) string {
	path := filepath.Join(stateDir, "handoffs", claude.EncodeProjectPath(workspace)+".md")
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func resolveWorkspace(in Input) string {
	if in.CWD != "" {
		return filepath.Clean(in.CWD)
	}
	if len(in.WorkspacePaths) > 0 && in.WorkspacePaths[0] != "" {
		return filepath.Clean(in.WorkspacePaths[0])
	}
	return ""
}
