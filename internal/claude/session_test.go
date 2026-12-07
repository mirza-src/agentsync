package claude

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mirza-src/agentsync/internal/model"
)

func TestEncodeProjectPath(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"/home/mirza", "-home-mirza"},
		{"/home/mirza/.dotfiles", "-home-mirza--dotfiles"},
		{"/home/mirza/src/personal/agentsync", "-home-mirza-src-personal-agentsync"},
	}
	for _, tc := range tests {
		if got := EncodeProjectPath(tc.in); got != tc.want {
			t.Fatalf("EncodeProjectPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCreateReadAppendAndMoveSession(t *testing.T) {
	claudeDir := t.TempDir()
	ws1 := filepath.Join(t.TempDir(), "proj-a")
	ws2 := filepath.Join(t.TempDir(), "proj-b")
	now := time.Now().UTC().Truncate(time.Second)

	turns := []model.Turn{
		{Role: model.RoleUser, Content: "hello claude", Timestamp: now},
		{Role: model.RoleAssistant, Content: "hi there", Timestamp: now.Add(time.Second)},
	}

	leaf, path, err := CreateOrAppendSession(claudeDir, ws1, "sess-1", "Test Session", turns, "")
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if leaf == "" {
		t.Fatalf("expected non-empty leaf uuid")
	}

	sess, err := ReadSession(path)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if sess.Workspace != ws1 || len(sess.Turns) != 2 || sess.Title != "Test Session" {
		t.Fatalf("unexpected session: %+v", sess)
	}

	// Append a follow-up turn.
	leaf2, _, err := CreateOrAppendSession(claudeDir, ws1, "sess-1", "", []model.Turn{
		{Role: model.RoleUser, Content: "follow up", Timestamp: now.Add(2 * time.Second)},
	}, leaf)
	if err != nil {
		t.Fatalf("append failed: %v", err)
	}
	if leaf2 == leaf {
		t.Fatalf("expected new leaf uuid after append")
	}

	// Move to ws2.
	oldWS, newPath, err := MoveSession(claudeDir, "sess-1", ws2)
	if err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if oldWS != ws1 {
		t.Fatalf("oldWS = %q, want %q", oldWS, ws1)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected old session file removed")
	}
	moved, err := ReadSession(newPath)
	if err != nil {
		t.Fatalf("read moved failed: %v", err)
	}
	if moved.Workspace != ws2 || len(moved.Turns) != 3 {
		t.Fatalf("unexpected moved session: ws=%q turns=%d", moved.Workspace, len(moved.Turns))
	}
}
