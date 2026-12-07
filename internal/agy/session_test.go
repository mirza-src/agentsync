package agy

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mirza-src/agentsync/internal/model"
)

func TestCreateReadAppendAndMoveSession(t *testing.T) {
	agyDir := t.TempDir()
	ws1 := filepath.Join(t.TempDir(), "alpha")
	ws2 := filepath.Join(t.TempDir(), "beta")
	now := time.Now().UTC().Truncate(time.Second)

	turns := []model.Turn{
		{Role: model.RoleUser, Content: "build a CLI", Timestamp: now},
		{Role: model.RoleAssistant, Content: "sure, let's design it", Timestamp: now.Add(time.Second)},
	}

	convID, dbPath, err := CreateOrAppendSession(agyDir, ws1, "", "CLI Design", turns)
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	db, err := openSQLite(dbPath, true)
	if err != nil {
		t.Fatalf("open created db: %v", err)
	}
	var uv int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil || uv != 1 {
		_ = db.Close()
		t.Fatalf("expected PRAGMA user_version = 1, got %d (err=%v)", uv, err)
	}
	_ = db.Close()

	sess, err := ReadSession(agyDir, convID)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if sess.Workspace != ws1 || sess.Title != "CLI Design" || len(sess.Turns) != 2 {
		t.Fatalf("unexpected session: %+v", sess)
	}
	if sess.Turns[0].Content != "build a CLI" || sess.Turns[1].Content != "sure, let's design it" {
		t.Fatalf("unexpected turns: %+v", sess.Turns)
	}

	// Append turn.
	_, _, err = CreateOrAppendSession(agyDir, ws1, convID, "CLI Design", []model.Turn{
		{Role: model.RoleUser, Content: "add tests too", Timestamp: now.Add(2 * time.Second)},
	})
	if err != nil {
		t.Fatalf("append failed: %v", err)
	}
	sess2, err := ReadSession(agyDir, convID)
	if err != nil {
		t.Fatalf("read after append failed: %v", err)
	}
	if len(sess2.Turns) != 3 {
		t.Fatalf("got %d turns, want 3", len(sess2.Turns))
	}

	// Move workspace.
	oldWS, err := MoveSession(agyDir, convID, ws2)
	if err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if oldWS != ws1 {
		t.Fatalf("oldWS = %q, want %q", oldWS, ws1)
	}
	moved, err := ReadSession(agyDir, convID)
	if err != nil {
		t.Fatalf("read after move failed: %v", err)
	}
	if moved.Workspace != ws2 {
		t.Fatalf("moved workspace = %q, want %q", moved.Workspace, ws2)
	}
}
