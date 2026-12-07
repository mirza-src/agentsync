package provider

import (
	"fmt"
	"strings"

	"github.com/mirza-src/agentsync/internal/model"
)

// ResolveRules parses one or more multi-agent sync rule expressions into deduplicated
// ordered (source, destination) provider pairs.
//
// Supported rule syntax (case-insensitive, comma-separated items allowed in a single string):
//   - "* <-> *" (or "both", "all")       : all registered agents sync bidirectionally
//   - "* -> agy"                         : every other agent syncs into agy
//   - "claude -> *"                      : claude syncs out to every other agent
//   - "claude <-> agy"                   : bidirectional between claude and agy
//   - "claude -> agy" / "claude-to-agy"  : one-way from claude to agy
//   - "agy <- claude"                    : reverse arrow (same as claude -> agy)
//   - "none" / "off"                     : disable syncing
func (r *Registry) ResolveRules(rules []string) ([][2]Provider, error) {
	if len(rules) == 0 {
		return r.ResolveRules([]string{"* <-> *"})
	}

	var tokens []string
	for _, raw := range rules {
		for _, part := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(part); t != "" {
				tokens = append(tokens, t)
			}
		}
	}
	if len(tokens) == 0 {
		return nil, nil
	}

	seen := make(map[string]bool)
	var pairs [][2]Provider
	addPair := func(src, dst Provider) {
		if src.Name() == dst.Name() {
			return
		}
		key := string(src.Name()) + "->" + string(dst.Name())
		if seen[key] {
			return
		}
		seen[key] = true
		pairs = append(pairs, [2]Provider{src, dst})
	}

	expand := func(expr string) ([]Provider, error) {
		expr = strings.ToLower(strings.TrimSpace(expr))
		if expr == "*" || expr == "all" {
			return r.All(), nil
		}
		var out []Provider
		for _, piece := range strings.Split(expr, "+") {
			name := strings.TrimSpace(piece)
			if name == "" {
				continue
			}
			p, err := r.MustGet(model.Source(name))
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("empty agent selector in rule")
		}
		return out, nil
	}

	for _, tok := range tokens {
		low := strings.ToLower(strings.TrimSpace(tok))
		switch low {
		case "none", "off", "disabled":
			return nil, nil
		case "both", "bi", "bidirectional", "all", "*":
			for _, a := range r.All() {
				for _, b := range r.All() {
					addPair(a, b)
				}
			}
			continue
		case "c2a":
			low = "claude -> agy"
		case "a2c":
			low = "agy -> claude"
		}

		switch {
		case strings.Contains(low, "<->"):
			parts := strings.Split(low, "<->")
			if len(parts) != 2 {
				return nil, fmt.Errorf("invalid sync rule %q", tok)
			}
			left, err := expand(parts[0])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			right, err := expand(parts[1])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			for _, a := range left {
				for _, b := range right {
					addPair(a, b)
					addPair(b, a)
				}
			}

		case strings.Contains(low, "->"):
			parts := strings.Split(low, "->")
			if len(parts) != 2 {
				return nil, fmt.Errorf("invalid sync rule %q", tok)
			}
			srcs, err := expand(parts[0])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			dsts, err := expand(parts[1])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			for _, a := range srcs {
				for _, b := range dsts {
					addPair(a, b)
				}
			}

		case strings.Contains(low, "<-"):
			parts := strings.Split(low, "<-")
			if len(parts) != 2 {
				return nil, fmt.Errorf("invalid sync rule %q", tok)
			}
			dsts, err := expand(parts[0])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			srcs, err := expand(parts[1])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			for _, a := range srcs {
				for _, b := range dsts {
					addPair(a, b)
				}
			}

		case strings.Contains(low, "-to-"):
			parts := strings.Split(low, "-to-")
			if len(parts) != 2 {
				return nil, fmt.Errorf("invalid sync rule %q", tok)
			}
			srcs, err := expand(parts[0])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			dsts, err := expand(parts[1])
			if err != nil {
				return nil, fmt.Errorf("invalid sync rule %q: %w", tok, err)
			}
			for _, a := range srcs {
				for _, b := range dsts {
					addPair(a, b)
				}
			}

		default:
			return nil, fmt.Errorf("invalid sync rule %q (examples: \"* <-> *\", \"* -> agy\", \"claude <-> agy\", \"none\")", tok)
		}
	}

	return pairs, nil
}

// AllowsDirection reports whether rules permit syncing from src to dst.
func (r *Registry) AllowsDirection(rules []string, src, dst model.Source) bool {
	pairs, err := r.ResolveRules(rules)
	if err != nil {
		return false
	}
	for _, p := range pairs {
		if p[0].Name() == src && p[1].Name() == dst {
			return true
		}
	}
	return false
}

// CommonRulePresets returns a clean cycle of rule presets tailored to the registered providers
// (used by the interactive TUI picker).
func (r *Registry) CommonRulePresets() [][]string {
	presets := [][]string{
		{"* <-> *"},
	}
	all := r.All()
	// Add "* -> <agent>" for each registered agent (fan-in).
	for _, p := range all {
		presets = append(presets, []string{fmt.Sprintf("* -> %s", p.Name())})
	}
	// If more than 2 agents are registered, add pairwise bidirectional options.
	if len(all) > 2 {
		for i := 0; i < len(all); i++ {
			for j := i + 1; j < len(all); j++ {
				presets = append(presets, []string{fmt.Sprintf("%s <-> %s", all[i].Name(), all[j].Name())})
			}
		}
	}
	presets = append(presets, []string{"none"})
	return presets
}
