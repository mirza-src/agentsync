package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// EncodeProjectPath matches Claude Code's project folder naming under ~/.claude/projects/:
// every character outside [A-Za-z0-9-] is replaced with '-'.
func EncodeProjectPath(absPath string) string {
	clean := filepath.Clean(absPath)
	var b strings.Builder
	b.Grow(len(clean))
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	enc := b.String()
	if len(enc) > 200 {
		h := sha256.Sum256([]byte(clean))
		enc = enc[:190] + "-" + hex.EncodeToString(h[:4])
	}
	return enc
}

func ProjectDir(claudeDir, absWorkspace string) string {
	return filepath.Join(claudeDir, "projects", EncodeProjectPath(absWorkspace))
}

func MemoryDir(claudeDir, absWorkspace string) string {
	return filepath.Join(ProjectDir(claudeDir, absWorkspace), "memory")
}

func SessionPath(claudeDir, absWorkspace, sessionID string) string {
	return filepath.Join(ProjectDir(claudeDir, absWorkspace), sessionID+".jsonl")
}
