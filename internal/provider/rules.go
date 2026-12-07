package provider

import (
	"fmt"
	"strings"

	"github.com/mirza-src/agentsync/internal/model"
)

// ResolveRules parses one or more multi-agent sync rule expressions into deduplicated
// ordered (source, destination) provider pairs.
//
// Canonical rule grammar (case-insensitive):
//   - "* <-> *" (or "all")     : full mesh across every registered agent
//   - "* -> agy"               : every other agent syncs into agy
//   - "* -> ~claude"           : every agent syncs into every agent except claude (negation: ~ or !)
//   - "claude -> *"            : claude syncs out to every other agent
//   - "claude <-> agy"         : bidirectional between claude and agy
//   - "claude+codex -> agy"    : multiple sources into one or more targets
//   - "agy <- claude"          : reverse arrow (same as claude -> agy)
//   - "none"                   : disable syncing
func (r *Registry) ResolveRules(rules []string) ([][2]Provider, error) {
	if len(rules) == 0 {
		return r.ResolveRules([]string{"* <-> *"})
	}

	var tokens []string
	for _, raw := range rules {
		if t := strings.TrimSpace(raw); t != "" {
			tokens = append(tokens, t)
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
		// Negation selector: "~claude", "!claude", "~claude+opencode", or "~claude+~opencode"
		// expands to all registered providers EXCEPT the excluded ones.
		if strings.HasPrefix(expr, "~") || strings.HasPrefix(expr, "!") {
			rawExcl := strings.TrimLeft(expr, "~!")
			excluded := make(map[model.Source]bool)
			for _, piece := range strings.Split(rawExcl, "+") {
				name := strings.TrimLeft(strings.TrimSpace(piece), "~!")
				if name == "" {
					continue
				}
				p, err := r.MustGet(model.Source(name))
				if err != nil {
					return nil, err
				}
				excluded[p.Name()] = true
			}
			if len(excluded) == 0 {
				return nil, fmt.Errorf("empty negated agent selector %q", expr)
			}
			var out []Provider
			for _, p := range r.All() {
				if !excluded[p.Name()] {
					out = append(out, p)
				}
			}
			return out, nil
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
		case "all", "*":
			for _, a := range r.All() {
				for _, b := range r.All() {
					addPair(a, b)
				}
			}
			continue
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

		default:
			return nil, fmt.Errorf("invalid sync rule %q (examples: \"* <-> *\", \"all\", \"* -> agy\", \"claude <-> agy\", \"none\")", tok)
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

// BuildRuleFromFlags builds an arrow rule expression from --from / --to / --bi CLI flags.
func BuildRuleFromFlags(from, to string, bi bool) (string, error) {
	normSide := func(s string) string {
		s = strings.TrimSpace(s)
		if s == "" {
			return "*"
		}
		if strings.EqualFold(s, "all") || s == "*" {
			return "*"
		}
		parts := strings.Split(s, ",")
		var clean []string
		for _, p := range parts {
			if t := strings.TrimSpace(p); t != "" {
				clean = append(clean, t)
			}
		}
		return strings.Join(clean, "+")
	}

	if strings.TrimSpace(from) == "" && strings.TrimSpace(to) == "" {
		if bi {
			return "* <-> *", nil
		}
		return "", nil
	}
	lhs := normSide(from)
	rhs := normSide(to)
	op := "->"
	if bi {
		op = "<->"
	}
	return fmt.Sprintf("%s %s %s", lhs, op, rhs), nil
}
