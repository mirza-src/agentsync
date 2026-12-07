package model

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type AssetMode string

const (
	AssetModeCopy    AssetMode = "copy"
	AssetModeSymlink AssetMode = "symlink"
)

func ParseAssetMode(s string) (AssetMode, error) {
	switch AssetMode(strings.ToLower(strings.TrimSpace(s))) {
	case "", AssetModeCopy:
		return AssetModeCopy, nil
	case AssetModeSymlink, "link":
		return AssetModeSymlink, nil
	default:
		return "", fmt.Errorf("invalid asset mode %q (use copy or symlink)", s)
	}
}

type SessionEngine string

const (
	EngineNative SessionEngine = "native"
	EngineHooks  SessionEngine = "hooks"
)

func ParseSessionEngine(s string) (SessionEngine, error) {
	switch SessionEngine(strings.ToLower(strings.TrimSpace(s))) {
	case "", EngineNative, "sqlite":
		return EngineNative, nil
	case EngineHooks, "hook":
		return EngineHooks, nil
	default:
		return "", fmt.Errorf("invalid session engine %q (use native or hooks)", s)
	}
}

type Source string

const (
	SourceClaude   Source = "claude"
	SourceAgy      Source = "agy"
	SourceOpenCode Source = "opencode"
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

type Turn struct {
	ID            string
	Role          Role
	Content       string
	Thinking      string
	ToolSummaries []string
	Timestamp     time.Time
	SourceIndex   int
}

func (t Turn) RenderedText() string {
	var parts []string
	if s := strings.TrimSpace(t.Content); s != "" {
		parts = append(parts, s)
	}
	if len(t.ToolSummaries) > 0 {
		parts = append(parts, strings.Join(t.ToolSummaries, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

type Session struct {
	Source    Source
	ID        string
	Workspace string
	Title     string
	CreatedAt time.Time
	UpdatedAt time.Time
	Turns     []Turn
	FilePath  string
	LastUUID  string // Claude leaf UUID when Source == SourceClaude
}

type ProjectInfo struct {
	Path         string
	ClaudeCount  int
	AgyCount     int
	Counts       map[Source]int
	HasMemory    bool
	HasSkills    bool
	LastModified time.Time
}

type SyncStats struct {
	SessionsCreatedAgy    int
	SessionsUpdatedAgy    int
	SessionsCreatedClaude int
	SessionsUpdatedClaude int
	SessionsCreated       map[Source]int
	SessionsUpdated       map[Source]int
	SessionsSkipped       int
	SkillsSynced          int
	MemoriesSynced        int
	Errors                []string
}

func (s *SyncStats) RecordCreated(dst Source) {
	if s.SessionsCreated == nil {
		s.SessionsCreated = make(map[Source]int)
	}
	s.SessionsCreated[dst]++
	if dst == SourceAgy {
		s.SessionsCreatedAgy++
	} else if dst == SourceClaude {
		s.SessionsCreatedClaude++
	}
}

func (s *SyncStats) RecordUpdated(dst Source) {
	if s.SessionsUpdated == nil {
		s.SessionsUpdated = make(map[Source]int)
	}
	s.SessionsUpdated[dst]++
	if dst == SourceAgy {
		s.SessionsUpdatedAgy++
	} else if dst == SourceClaude {
		s.SessionsUpdatedClaude++
	}
}

func (s SyncStats) TotalSessionChanges() int {
	total := 0
	for _, n := range s.SessionsCreated {
		total += n
	}
	for _, n := range s.SessionsUpdated {
		total += n
	}
	return total
}

func (s SyncStats) FormatSessionCounts(providers []string) string {
	seen := make(map[string]bool)
	var names []string
	for _, p := range providers {
		if !seen[p] {
			seen[p] = true
			names = append(names, p)
		}
	}
	for p := range s.SessionsCreated {
		if !seen[string(p)] {
			seen[string(p)] = true
			names = append(names, string(p))
		}
	}
	for p := range s.SessionsUpdated {
		if !seen[string(p)] {
			seen[string(p)] = true
			names = append(names, string(p))
		}
	}
	sort.Strings(names)
	var parts []string
	for _, n := range names {
		src := Source(n)
		parts = append(parts, fmt.Sprintf("+%s:%d ~%s:%d", n, s.SessionsCreated[src], n, s.SessionsUpdated[src]))
	}
	parts = append(parts, fmt.Sprintf("skipped:%d", s.SessionsSkipped))
	return strings.Join(parts, " ")
}
