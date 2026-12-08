package model

import "testing"

func TestToolCallCrossAgentMatrix(t *testing.T) {
	cases := []struct {
		name           string
		rawName        string
		rawArgs        map[string]any
		wantCanonical  string
		wantClaudeName string
		wantOCName     string
		checkClaude    func(t *testing.T, in map[string]any)
		checkOC        func(t *testing.T, in map[string]any)
	}{
		{
			name:           "agy read_file line range to claude/opencode",
			rawName:        "read_file",
			rawArgs:        map[string]any{"Path": "/a/b.go", "StartLine": 10, "EndLine": 25},
			wantCanonical:  "read",
			wantClaudeName: "Read",
			wantOCName:     "read",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["file_path"] != "/a/b.go" || in["offset"] != 10 || in["limit"] != 16 {
					t.Fatalf("unexpected claude Read input: %+v", in)
				}
			},
			checkOC: func(t *testing.T, in map[string]any) {
				if in["path"] != "/a/b.go" || in["offset"] != 10 || in["limit"] != 16 {
					t.Fatalf("unexpected opencode read input: %+v", in)
				}
			},
		},
		{
			name:           "agy edit_file to claude/opencode",
			rawName:        "edit_file",
			rawArgs:        map[string]any{"Path": "/a/b.go", "Target": "old", "Replacement": "new"},
			wantCanonical:  "edit",
			wantClaudeName: "Edit",
			wantOCName:     "edit",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["file_path"] != "/a/b.go" || in["old_string"] != "old" || in["new_string"] != "new" {
					t.Fatalf("unexpected claude Edit input: %+v", in)
				}
			},
			checkOC: func(t *testing.T, in map[string]any) {
				if in["filePath"] != "/a/b.go" || in["oldString"] != "old" || in["newString"] != "new" {
					t.Fatalf("unexpected opencode edit input: %+v", in)
				}
			},
		},
		{
			name:           "claude Edit with replace_all to opencode",
			rawName:        "Edit",
			rawArgs:        map[string]any{"file_path": "/a/b.go", "old_string": "foo", "new_string": "bar", "replace_all": true},
			wantCanonical:  "edit",
			wantClaudeName: "Edit",
			wantOCName:     "edit",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["replace_all"] != true {
					t.Fatalf("expected replace_all=true, got %+v", in)
				}
			},
			checkOC: func(t *testing.T, in map[string]any) {
				if in["replaceAll"] != true {
					t.Fatalf("expected replaceAll=true, got %+v", in)
				}
			},
		},
		{
			name:           "agy write_file to claude/opencode",
			rawName:        "write_file",
			rawArgs:        map[string]any{"Path": "/a/c.go", "Content": "package c\n"},
			wantCanonical:  "write",
			wantClaudeName: "Write",
			wantOCName:     "write",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["file_path"] != "/a/c.go" || in["content"] != "package c\n" {
					t.Fatalf("unexpected claude Write input: %+v", in)
				}
			},
			checkOC: func(t *testing.T, in map[string]any) {
				if in["filePath"] != "/a/c.go" || in["content"] != "package c\n" {
					t.Fatalf("unexpected opencode write input: %+v", in)
				}
			},
		},
		{
			name:           "agy run_command to claude Bash / opencode shell",
			rawName:        "run_command",
			rawArgs:        map[string]any{"CommandLine": "go test ./...", "toolSummary": "Run tests"},
			wantCanonical:  "bash",
			wantClaudeName: "Bash",
			wantOCName:     "shell",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["command"] != "go test ./..." || in["description"] != "Run tests" {
					t.Fatalf("unexpected claude Bash input: %+v", in)
				}
			},
			checkOC: func(t *testing.T, in map[string]any) {
				if in["command"] != "go test ./..." || in["description"] != "Run tests" {
					t.Fatalf("unexpected opencode shell input: %+v", in)
				}
			},
		},
		{
			name:           "opencode shell round-trip to claude Bash",
			rawName:        "shell",
			rawArgs:        map[string]any{"command": "git status"},
			wantCanonical:  "bash",
			wantClaudeName: "Bash",
			wantOCName:     "shell",
		},
		{
			name:           "opencode glob to claude Glob",
			rawName:        "glob",
			rawArgs:        map[string]any{"pattern": "**/*.go", "path": "/repo"},
			wantCanonical:  "glob",
			wantClaudeName: "Glob",
			wantOCName:     "glob",
		},
		{
			name:           "opencode grep with limit to claude Grep",
			rawName:        "grep",
			rawArgs:        map[string]any{"pattern": "TODO", "path": "/repo", "limit": 20},
			wantCanonical:  "grep",
			wantClaudeName: "Grep",
			wantOCName:     "grep",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["head_limit"] != 20 {
					t.Fatalf("expected head_limit=20, got %+v", in)
				}
			},
			checkOC: func(t *testing.T, in map[string]any) {
				if in["limit"] != 20 {
					t.Fatalf("expected limit=20, got %+v", in)
				}
			},
		},
		{
			name:           "agy search_web to claude/opencode",
			rawName:        "search_web",
			rawArgs:        map[string]any{"query": "nix home-manager launchd"},
			wantCanonical:  "websearch",
			wantClaudeName: "WebSearch",
			wantOCName:     "websearch",
		},
		{
			name:           "claude WebFetch with prompt",
			rawName:        "WebFetch",
			rawArgs:        map[string]any{"url": "https://example.com", "prompt": "extract title"},
			wantCanonical:  "webfetch",
			wantClaudeName: "WebFetch",
			wantOCName:     "webfetch",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["url"] != "https://example.com" || in["prompt"] != "extract title" {
					t.Fatalf("unexpected WebFetch input: %+v", in)
				}
			},
		},
		{
			name:           "agy invoke_subagent to claude Agent / opencode task",
			rawName:        "invoke_subagent",
			rawArgs:        map[string]any{"Role": "Code Reviewer", "TypeName": "research", "Prompt": "check diffs"},
			wantCanonical:  "agent",
			wantClaudeName: "Agent",
			wantOCName:     "task",
			checkClaude: func(t *testing.T, in map[string]any) {
				if in["description"] != "Code Reviewer" || in["subagent_type"] != "research" || in["prompt"] != "check diffs" {
					t.Fatalf("unexpected Agent input: %+v", in)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			norm, ok := NormalizeToolCall("id1", tc.rawName, tc.rawArgs)
			if !ok {
				t.Fatalf("NormalizeToolCall(%q) returned false", tc.rawName)
			}
			if norm.Name != tc.wantCanonical {
				t.Fatalf("canonical name = %q, want %q", norm.Name, tc.wantCanonical)
			}
			cName, cIn := norm.ToClaude()
			if cName != tc.wantClaudeName {
				t.Fatalf("ToClaude name = %q, want %q", cName, tc.wantClaudeName)
			}
			if tc.checkClaude != nil {
				tc.checkClaude(t, cIn)
			}
			ocName, ocIn := norm.ToOpenCode()
			if ocName != tc.wantOCName {
				t.Fatalf("ToOpenCode name = %q, want %q", ocName, tc.wantOCName)
			}
			if tc.checkOC != nil {
				tc.checkOC(t, ocIn)
			}
		})
	}

	// Internal noise tools across all 3 agents must be dropped.
	for _, noise := range []string{
		"update_steps", "manage_task", "ask_question", "swarm",
		"TodoWrite", "AskUserQuestion", "ToolSearch", "Skill", "Artifact",
		"SendMessage", "ListAgents", "question",
	} {
		if _, ok := NormalizeToolCall("n", noise, map[string]any{}); ok {
			t.Fatalf("expected noise tool %q to be filtered out", noise)
		}
	}
}
