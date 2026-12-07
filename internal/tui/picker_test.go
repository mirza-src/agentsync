package tui

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mirza-src/agentsync/internal/model"
)

func TestTreePickerNavigationAndSelection(t *testing.T) {
	root := t.TempDir()
	projA := filepath.Join(root, "src", "projA")
	projB := filepath.Join(root, "src", "projB")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}

	discovered := []model.ProjectInfo{
		{Path: projA, ClaudeCount: 3, Counts: map[model.Source]int{model.SourceClaude: 3}},
	}
	m := newTreePicker("Pick", root, discovered, true, true, []string{"* -> agy"}, nil, []model.Source{model.SourceClaude, model.SourceAgy}, nil)
	if len(m.nodes) < 3 {
		t.Fatalf("expected ancestors of discovered project auto-expanded, got %d nodes", len(m.nodes))
	}

	// Move down to projA and toggle selection with space -> switches off allProjects.
	foundIdx := -1
	for i, n := range m.nodes {
		if n.Path == projA {
			foundIdx = i
			break
		}
	}
	if foundIdx < 0 {
		t.Fatalf("projA not visible in initial tree")
	}
	for m.cursor < foundIdx {
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if m.allProjects {
		t.Fatalf("expected allProjects=false after toggling specific dir")
	}
	if !m.selected[projA] {
		t.Fatalf("expected projA selected")
	}

	// Toggle discovered-only filter ('d') -> only projA shown.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if len(m.nodes) != 1 || m.nodes[0].Path != projA {
		t.Fatalf("expected only projA in discovered-only view, got %+v", m.nodes)
	}

	// Open inline rule editor with 'r', pick "Bidirectional — all agents" (row 1), press enter.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if m.editor == nil {
		t.Fatalf("expected inline rule editor opened after 'r'")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.editor != nil {
		t.Fatalf("expected rule editor closed after enter")
	}
	if len(m.rules[projA]) != 1 || m.rules[projA][0] != "* <-> *" {
		t.Fatalf("expected projA rule '* <-> *', got %v", m.rules[projA])
	}

	// Save with 's'.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if !m.saved {
		t.Fatalf("expected saved=true after pressing 's'")
	}
}

func TestCompileAgentFlowsMultiAgent(t *testing.T) {
	agents := []model.Source{"claude", "agy", "opencode"}

	// All both -> "* <-> *"
	got := compileAgentFlows(agents, map[model.Source]agentFlow{
		"claude": flowBoth, "agy": flowBoth, "opencode": flowBoth,
	})
	if len(got) != 1 || got[0] != "* <-> *" {
		t.Fatalf("all both: got %v", got)
	}

	// Fan-in to agy -> "* -> agy"
	got = compileAgentFlows(agents, map[model.Source]agentFlow{
		"claude": flowOut, "agy": flowIn, "opencode": flowOut,
	})
	if len(got) != 1 || got[0] != "* -> agy" {
		t.Fatalf("fan-in agy: got %v", got)
	}

	// Custom 3-agent: claude <-> agy plus opencode -> claude, opencode -> agy
	got = compileAgentFlows(agents, map[model.Source]agentFlow{
		"claude": flowBoth, "agy": flowBoth, "opencode": flowOut,
	})
	if len(got) != 3 || got[0] != "claude <-> agy" {
		t.Fatalf("custom 3-agent: got %v", got)
	}

	// All off -> "none"
	got = compileAgentFlows(agents, map[model.Source]agentFlow{
		"claude": flowOff, "agy": flowOff, "opencode": flowOff,
	})
	if len(got) != 1 || got[0] != "none" {
		t.Fatalf("all off: got %v", got)
	}
}

func TestSessionPickerFiltering(t *testing.T) {
	sessions := []model.Session{
		{Source: model.SourceClaude, ID: "aaaa1111", Title: "Fix Nix Flake", Workspace: "/home/u/dots"},
		{Source: model.SourceAgy, ID: "bbbb2222", Title: "Build Go Daemon", Workspace: "/home/u/agentsync"},
	}
	m := &sessionPickerModel{all: sessions, filtered: sessions, height: 10}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	for _, r := range "daemon" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.filtered) != 1 || m.filtered[0].ID != "bbbb2222" {
		t.Fatalf("unexpected filtered sessions: %+v", m.filtered)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.picked == nil || m.picked.ID != "bbbb2222" {
		t.Fatalf("expected bbbb2222 picked, got %+v", m.picked)
	}
}
