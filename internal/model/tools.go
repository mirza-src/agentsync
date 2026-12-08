package model

import (
	"fmt"
	"strings"
)

// ToolMode controls how tool calls are represented when syncing sessions.
type ToolMode string

const (
	// ToolModeNative maps tool calls to each target agent's native structured tool format
	// (e.g., Claude Code tool_use/tool_result blocks, OpenCode type:"tool" parts) and drops
	// agent-internal noise tools like update_steps / TodoWrite.
	ToolModeNative ToolMode = "native"
	// ToolModeNone strips tool calls and skips tool-only turns, syncing human-readable prose only.
	ToolModeNone ToolMode = "none"
)

func ParseToolMode(s string) (ToolMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "native", "structured":
		return ToolModeNative, nil
	case "none", "prose", "off", "false":
		return ToolModeNone, nil
	default:
		return "", fmt.Errorf("invalid tool mode %q (use native or none)", s)
	}
}

// ToolCall represents a normalized cross-agent tool invocation.
type ToolCall struct {
	ID      string
	Name    string // canonical name: read, edit, write, bash, glob, grep, websearch, agent, or raw name
	Input   map[string]any
	Summary string
	Result  string
}

var noiseTools = map[string]bool{
	// Antigravity internal orchestration / UI tools
	"update_steps":     true,
	"manage_task":      true,
	"manage_subagents": true,
	"schedule":         true,
	"ask_question":     true,
	"send_message":     true,
	"define_subagent":  true,
	"swarm":            true,
	"run_workflow":     true,
	"notify_user":      true,
	"task_boundary":    true,
	// Claude Code internal UI/planning tools
	"todowrite":       true,
	"todoread":        true,
	"taskcreate":      true,
	"taskupdate":      true,
	"tasklist":        true,
	"taskget":         true,
	"taskstop":        true,
	"taskoutput":      true,
	"askuserquestion": true,
	"enterplanmode":   true,
	"exitplanmode":    true,
	"skill":           true,
	"toolsearch":      true,
	"artifact":        true,
	// OpenCode internal UI/planning tools
	"todowrite_tool": true,
	"question":       true,
	"sendmessage":    true,
	"listagents":     true,
}

// IsNoiseTool reports whether a tool is an agent-internal UI/planning helper
// that should not be mirrored as a tool call into other agents.
func IsNoiseTool(name string) bool {
	return noiseTools[strings.ToLower(strings.TrimSpace(name))]
}

// NormalizeToolCall converts a provider-specific tool call into the canonical model.ToolCall.
// Returns (ToolCall{}, false) for empty or internal noise tools.
func NormalizeToolCall(id, rawName string, rawArgs map[string]any) (ToolCall, bool) {
	name := strings.TrimSpace(rawName)
	if name == "" || IsNoiseTool(name) {
		return ToolCall{}, false
	}

	lower := strings.ToLower(name)
	in := make(map[string]any)
	canonical := name

	switch lower {
	case "read_file", "read", "view_file", "view_file_outline", "view_code_item":
		canonical = "read"
		if p := firstStr(rawArgs, "file_path", "Path", "path", "AbsolutePath", "filePath"); p != "" {
			in["path"] = p
		}
		startLine, hasStart := firstInt(rawArgs, "StartLine", "start_line")
		endLine, hasEnd := firstInt(rawArgs, "EndLine", "end_line")
		if offset, ok := firstInt(rawArgs, "offset"); ok && offset > 0 {
			in["offset"] = offset
		} else if hasStart && startLine > 0 {
			in["offset"] = startLine
		}
		if limit, ok := firstInt(rawArgs, "limit"); ok && limit > 0 {
			in["limit"] = limit
		} else if hasEnd && endLine > 0 {
			if hasStart && startLine > 0 && endLine >= startLine {
				in["limit"] = endLine - startLine + 1
			} else {
				in["limit"] = endLine
			}
		}

	case "edit_file", "edit", "replace_file_content", "multi_replace_file_content":
		canonical = "edit"
		if p := firstStr(rawArgs, "file_path", "Path", "path", "TargetFile", "filePath"); p != "" {
			in["path"] = p
		}
		if s := firstStr(rawArgs, "old_string", "Target", "oldString", "TargetContent"); s != "" {
			in["old_string"] = truncateStr(s, 8000)
		}
		if s := firstStr(rawArgs, "new_string", "Replacement", "newString", "ReplacementContent"); s != "" {
			in["new_string"] = truncateStr(s, 8000)
		}
		if b, ok := firstBool(rawArgs, "replace_all", "replaceAll"); ok && b {
			in["replace_all"] = true
		}

	case "write_file", "write", "write_to_file":
		canonical = "write"
		if p := firstStr(rawArgs, "file_path", "Path", "path", "TargetFile", "filePath"); p != "" {
			in["path"] = p
		}
		if s := firstStr(rawArgs, "content", "Content", "CodeContent"); s != "" {
			in["content"] = truncateStr(s, 8000)
		}

	case "run_command", "bash", "shell":
		canonical = "bash"
		if s := firstStr(rawArgs, "command", "CommandLine", "cmd"); s != "" {
			in["command"] = truncateStr(s, 4000)
		}
		if s := firstStr(rawArgs, "description", "toolSummary"); s != "" {
			in["description"] = truncateStr(s, 200)
		}

	case "glob", "find_by_name":
		canonical = "glob"
		if s := firstStr(rawArgs, "pattern", "Pattern"); s != "" {
			in["pattern"] = s
		}
		if s := firstStr(rawArgs, "path", "SearchDirectory"); s != "" {
			in["path"] = s
		}

	case "grep", "grep_search":
		canonical = "grep"
		if s := firstStr(rawArgs, "pattern", "Query", "query"); s != "" {
			in["pattern"] = s
		}
		if s := firstStr(rawArgs, "path", "SearchPath"); s != "" {
			in["path"] = s
		}
		if v, ok := firstInt(rawArgs, "limit", "head_limit"); ok && v > 0 {
			in["limit"] = v
		}

	case "search_web", "websearch", "web_search":
		canonical = "websearch"
		if s := firstStr(rawArgs, "query", "Query"); s != "" {
			in["query"] = s
		}

	case "webfetch", "web_fetch", "read_url_content":
		canonical = "webfetch"
		if s := firstStr(rawArgs, "url", "Url", "URL"); s != "" {
			in["url"] = s
		}
		if s := firstStr(rawArgs, "prompt", "Prompt"); s != "" {
			in["prompt"] = truncateStr(s, 1000)
		}

	case "invoke_subagent", "agent", "task":
		canonical = "agent"
		if s := firstStr(rawArgs, "description", "Role"); s != "" {
			in["description"] = truncateStr(s, 200)
		}
		if s := firstStr(rawArgs, "prompt", "Prompt"); s != "" {
			in["prompt"] = truncateStr(s, 4000)
		}
		if s := firstStr(rawArgs, "subagent_type", "TypeName", "subagentType"); s != "" {
			in["subagent_type"] = s
		}

	default:
		for k, v := range rawArgs {
			if s, ok := v.(string); ok {
				in[k] = truncateStr(s, 2000)
			} else {
				in[k] = v
			}
		}
	}

	tc := ToolCall{
		ID:    id,
		Name:  canonical,
		Input: in,
	}
	tc.Summary = tc.HumanSummary()
	return tc, true
}

// HumanSummary returns a concise human-readable description of the tool call.
func (tc ToolCall) HumanSummary() string {
	switch tc.Name {
	case "read":
		if p := firstStr(tc.Input, "path"); p != "" {
			return "Read " + p
		}
		return "Read file"
	case "edit":
		if p := firstStr(tc.Input, "path"); p != "" {
			return "Edited " + p
		}
		return "Edited file"
	case "write":
		if p := firstStr(tc.Input, "path"); p != "" {
			return "Wrote " + p
		}
		return "Wrote file"
	case "bash":
		if d := firstStr(tc.Input, "description"); d != "" {
			return "Ran: " + d
		}
		if c := firstStr(tc.Input, "command"); c != "" {
			return "Ran: " + truncateStr(c, 120)
		}
		return "Ran command"
	case "glob":
		if p := firstStr(tc.Input, "pattern"); p != "" {
			return "Glob " + p
		}
		return "Glob"
	case "grep":
		if p := firstStr(tc.Input, "pattern"); p != "" {
			return "Grep " + p
		}
		return "Grep"
	case "websearch":
		if q := firstStr(tc.Input, "query"); q != "" {
			return "WebSearch " + q
		}
		return "WebSearch"
	case "webfetch":
		if u := firstStr(tc.Input, "url"); u != "" {
			return "WebFetch " + u
		}
		return "WebFetch"
	case "agent":
		if d := firstStr(tc.Input, "description"); d != "" {
			return "Agent: " + d
		}
		return "Agent"
	default:
		return tc.Name
	}
}

// ResultText returns the tool result output or a concise synthetic completion message.
func (tc ToolCall) ResultText() string {
	if s := strings.TrimSpace(tc.Result); s != "" {
		return truncateStr(s, 4000)
	}
	if tc.Summary != "" {
		return tc.Summary + " (synced)"
	}
	return "Completed (synced)"
}

// ToClaude converts a canonical ToolCall to Claude Code's native tool_use name and input schema.
func (tc ToolCall) ToClaude() (string, map[string]any) {
	in := make(map[string]any)
	switch tc.Name {
	case "read":
		if p := firstStr(tc.Input, "path"); p != "" {
			in["file_path"] = p
		}
		if v, ok := tc.Input["offset"]; ok {
			in["offset"] = v
		}
		if v, ok := tc.Input["limit"]; ok {
			in["limit"] = v
		}
		return "Read", in
	case "edit":
		if p := firstStr(tc.Input, "path"); p != "" {
			in["file_path"] = p
		}
		if s := firstStr(tc.Input, "old_string"); s != "" {
			in["old_string"] = s
		} else {
			in["old_string"] = ""
		}
		if s := firstStr(tc.Input, "new_string"); s != "" {
			in["new_string"] = s
		} else {
			in["new_string"] = ""
		}
		if b, ok := firstBool(tc.Input, "replace_all"); ok && b {
			in["replace_all"] = true
		}
		return "Edit", in
	case "write":
		if p := firstStr(tc.Input, "path"); p != "" {
			in["file_path"] = p
		}
		if s := firstStr(tc.Input, "content"); s != "" {
			in["content"] = s
		} else {
			in["content"] = ""
		}
		return "Write", in
	case "bash":
		if c := firstStr(tc.Input, "command"); c != "" {
			in["command"] = c
		} else {
			in["command"] = ""
		}
		if d := firstStr(tc.Input, "description"); d != "" {
			in["description"] = d
		}
		return "Bash", in
	case "glob":
		if p := firstStr(tc.Input, "pattern"); p != "" {
			in["pattern"] = p
		}
		if p := firstStr(tc.Input, "path"); p != "" {
			in["path"] = p
		}
		return "Glob", in
	case "grep":
		if p := firstStr(tc.Input, "pattern"); p != "" {
			in["pattern"] = p
		}
		if p := firstStr(tc.Input, "path"); p != "" {
			in["path"] = p
		}
		if v, ok := tc.Input["limit"]; ok {
			in["head_limit"] = v
		}
		return "Grep", in
	case "websearch":
		if q := firstStr(tc.Input, "query"); q != "" {
			in["query"] = q
		}
		return "WebSearch", in
	case "webfetch":
		if u := firstStr(tc.Input, "url"); u != "" {
			in["url"] = u
		}
		if p := firstStr(tc.Input, "prompt"); p != "" {
			in["prompt"] = p
		}
		return "WebFetch", in
	case "agent":
		if d := firstStr(tc.Input, "description"); d != "" {
			in["description"] = d
		}
		if p := firstStr(tc.Input, "prompt"); p != "" {
			in["prompt"] = p
		}
		if st := firstStr(tc.Input, "subagent_type"); st != "" {
			in["subagent_type"] = st
		}
		return "Agent", in
	default:
		for k, v := range tc.Input {
			in[k] = v
		}
		return tc.Name, in
	}
}

// ToOpenCode converts a canonical ToolCall to OpenCode v2's native tool name and input schema.
func (tc ToolCall) ToOpenCode() (string, map[string]any) {
	in := make(map[string]any)
	switch tc.Name {
	case "read":
		if p := firstStr(tc.Input, "path"); p != "" {
			in["path"] = p
		}
		if v, ok := tc.Input["offset"]; ok {
			in["offset"] = v
		}
		if v, ok := tc.Input["limit"]; ok {
			in["limit"] = v
		}
		return "read", in
	case "edit":
		if p := firstStr(tc.Input, "path"); p != "" {
			in["filePath"] = p
		}
		if s := firstStr(tc.Input, "old_string"); s != "" {
			in["oldString"] = s
		}
		if s := firstStr(tc.Input, "new_string"); s != "" {
			in["newString"] = s
		}
		if b, ok := firstBool(tc.Input, "replace_all"); ok && b {
			in["replaceAll"] = true
		}
		return "edit", in
	case "write":
		if p := firstStr(tc.Input, "path"); p != "" {
			in["filePath"] = p
		}
		if s := firstStr(tc.Input, "content"); s != "" {
			in["content"] = s
		}
		return "write", in
	case "bash":
		if c := firstStr(tc.Input, "command"); c != "" {
			in["command"] = c
		}
		if d := firstStr(tc.Input, "description"); d != "" {
			in["description"] = d
		}
		return "shell", in
	case "glob":
		if p := firstStr(tc.Input, "pattern"); p != "" {
			in["pattern"] = p
		}
		if p := firstStr(tc.Input, "path"); p != "" {
			in["path"] = p
		}
		return "glob", in
	case "grep":
		if p := firstStr(tc.Input, "pattern"); p != "" {
			in["pattern"] = p
		}
		if p := firstStr(tc.Input, "path"); p != "" {
			in["path"] = p
		}
		if v, ok := tc.Input["limit"]; ok {
			in["limit"] = v
		}
		return "grep", in
	case "websearch":
		if q := firstStr(tc.Input, "query"); q != "" {
			in["query"] = q
		}
		return "websearch", in
	case "webfetch":
		if u := firstStr(tc.Input, "url"); u != "" {
			in["url"] = u
		}
		return "webfetch", in
	case "agent":
		if d := firstStr(tc.Input, "description"); d != "" {
			in["description"] = d
		}
		if p := firstStr(tc.Input, "prompt"); p != "" {
			in["prompt"] = p
		}
		return "task", in
	default:
		for k, v := range tc.Input {
			in[k] = v
		}
		return tc.Name, in
	}
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func firstInt(m map[string]any, keys ...string) (int, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch n := v.(type) {
			case float64:
				return int(n), true
			case int:
				return n, true
			case int64:
				return int(n), true
			}
		}
	}
	return 0, false
}

func firstBool(m map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if b, ok := v.(bool); ok {
				return b, true
			}
		}
	}
	return false, false
}

func truncateStr(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
