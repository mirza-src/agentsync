package opencode

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mirza-src/agentsync/internal/model"
)

func TestCreateReadAppendAndMoveSession(t *testing.T) {
	dataDir := t.TempDir()
	ws1 := filepath.Join(t.TempDir(), "repo-a")
	ws2 := filepath.Join(t.TempDir(), "repo-b")
	now := time.Now().UTC().Truncate(time.Millisecond)

	turns := []model.Turn{
		{Role: model.RoleUser, Content: "explain opencode sync", Timestamp: now},
		{Role: model.RoleAssistant, Content: "it uses opencode.db sqlite tables", Timestamp: now.Add(time.Second)},
	}

	id, _, err := CreateOrAppendSession(dataDir, ws1, "", "OpenCode Test", turns)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}

	sess, err := ReadSession(dataDir, id)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if sess.Workspace != ws1 || sess.Title != "OpenCode Test" || len(sess.Turns) != 2 {
		t.Fatalf("unexpected session: %+v", sess)
	}

	// Append follow-up turn.
	if _, _, err := CreateOrAppendSession(dataDir, ws1, id, "", []model.Turn{
		{Role: model.RoleUser, Content: "great, add move too", Timestamp: now.Add(2 * time.Second)},
	}); err != nil {
		t.Fatalf("append failed: %v", err)
	}
	sess2, err := ReadSession(dataDir, id)
	if err != nil || len(sess2.Turns) != 3 {
		t.Fatalf("expected 3 turns after append, got %d (err=%v)", len(sess2.Turns), err)
	}

	// Move workspace.
	oldWS, _, err := MoveSession(dataDir, id, ws2)
	if err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if oldWS != ws1 {
		t.Fatalf("oldWS = %q, want %q", oldWS, ws1)
	}
	moved, err := ReadSession(dataDir, id)
	if err != nil || moved.Workspace != ws2 {
		t.Fatalf("moved workspace = %q, want %q (err=%v)", moved.Workspace, ws2, err)
	}
}
