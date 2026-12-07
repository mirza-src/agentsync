package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/mirza-src/agentsync/internal/model"
)

type agentFlow int

const (
	flowOff agentFlow = iota
	flowIn
	flowOut
	flowBoth
)

func (f agentFlow) String() string {
	switch f {
	case flowIn:
		return "in  "
	case flowOut:
		return "out "
	case flowBoth:
		return "both"
	default:
		return "off "
	}
}

func (f agentFlow) Description() string {
	switch f {
	case flowIn:
		return "receives only (sink)"
	case flowOut:
		return "sends only (source)"
	case flowBoth:
		return "sends & receives (bidirectional)"
	default:
		return "not synced"
	}
}

type rulePreset struct {
	Label   string
	Inherit bool
	Rules   []string
}

type ruleEditor struct {
	targetPath string // empty when editing global default rule
	inheritRef string // display string for inherited rule
	agents     []model.Source
	presets    []rulePreset
	flows      map[model.Source]agentFlow
	cursor     int // 0..len(presets)-1 are presets; len(presets)..len(presets)+len(agents)-1 are custom agents; last is "Apply custom"
}

var (
	styleModalBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("212")).
			Padding(1, 2)
	styleSection = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("117"))
	styleFlowOn  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42"))
	styleFlowOff = lipgloss.NewStyle().Foreground(lipgloss.Color("242"))
)

func newRuleEditor(targetPath, inheritRef string, agents []model.Source, currentRules []string, pairs [][2]model.Source) *ruleEditor {
	if len(agents) == 0 {
		agents = []model.Source{model.SourceClaude, model.SourceAgy}
	}

	var presets []rulePreset
	if targetPath != "" {
		lbl := "Inherit from parent / default"
		if inheritRef != "" {
			lbl += fmt.Sprintf(" (%s)", inheritRef)
		}
		presets = append(presets, rulePreset{Label: lbl, Inherit: true})
	}
	presets = append(presets, rulePreset{
		Label: "Bidirectional — all agents",
		Rules: []string{"* <-> *"},
	})
	for _, a := range agents {
		presets = append(presets, rulePreset{
			Label: fmt.Sprintf("Into %s only — all other agents → %s", a, a),
			Rules: []string{fmt.Sprintf("* -> %s", a)},
		})
	}
	presets = append(presets, rulePreset{
		Label: "Disable syncing (none)",
		Rules: []string{"none"},
	})

	// Derive initial per-agent flows from active pairs.
	sends := make(map[model.Source]bool)
	recvs := make(map[model.Source]bool)
	for _, p := range pairs {
		sends[p[0]] = true
		recvs[p[1]] = true
	}
	flows := make(map[model.Source]agentFlow, len(agents))
	for _, a := range agents {
		switch {
		case sends[a] && recvs[a]:
			flows[a] = flowBoth
		case sends[a]:
			flows[a] = flowOut
		case recvs[a]:
			flows[a] = flowIn
		default:
			flows[a] = flowOff
		}
	}

	ed := &ruleEditor{
		targetPath: targetPath,
		inheritRef: inheritRef,
		agents:     agents,
		presets:    presets,
		flows:      flows,
	}

	// Highlight matching preset initially if one matches currentRules.
	curStr := strings.Join(currentRules, ", ")
	if targetPath != "" && curStr == "" {
		ed.cursor = 0
	} else {
		for i, p := range presets {
			if !p.Inherit && strings.Join(p.Rules, ", ") == curStr {
				ed.cursor = i
				break
			}
		}
	}
	return ed
}

func (e *ruleEditor) totalRows() int {
	return len(e.presets) + len(e.agents) + 1 // +1 for "Apply custom flow"
}

func (e *ruleEditor) applyRowIdx() int {
	return len(e.presets) + len(e.agents)
}

// CompileCustomRules converts per-agent flows into clean, minimal arrow rules.
func (e *ruleEditor) CompileCustomRules() []string {
	return compileAgentFlows(e.agents, e.flows)
}

func compileAgentFlows(agents []model.Source, flows map[model.Source]agentFlow) []string {
	if len(agents) == 0 {
		return []string{"none"}
	}
	allBoth := true
	for _, a := range agents {
		if flows[a] != flowBoth {
			allBoth = false
			break
		}
	}
	if allBoth {
		return []string{"* <-> *"}
	}

	// Check single-sink fan-in pattern: one agent is `in` and all others are `out` or `both`.
	var sinks []model.Source
	allOthersSend := true
	for _, a := range agents {
		if flows[a] == flowIn {
			sinks = append(sinks, a)
		} else if flows[a] != flowOut && flows[a] != flowBoth {
			allOthersSend = false
		}
	}
	if len(sinks) == 1 && allOthersSend && len(agents) >= 2 {
		// Ensure no other agent also receives (i.e. others are strictly flowOut).
		othersOnlyOut := true
		for _, a := range agents {
			if a != sinks[0] && flows[a] != flowOut {
				othersOnlyOut = false
				break
			}
		}
		if othersOnlyOut {
			return []string{fmt.Sprintf("* -> %s", sinks[0])}
		}
	}

	var rules []string
	// Pairwise bidirectional between `both` agents.
	var bothAgents []model.Source
	for _, a := range agents {
		if flows[a] == flowBoth {
			bothAgents = append(bothAgents, a)
		}
	}
	for i := 0; i < len(bothAgents); i++ {
		for j := i + 1; j < len(bothAgents); j++ {
			rules = append(rules, fmt.Sprintf("%s <-> %s", bothAgents[i], bothAgents[j]))
		}
	}

	// One-way edges: out -> (in|both) and both -> in.
	var senders, receivers []model.Source
	for _, a := range agents {
		if flows[a] == flowOut {
			senders = append(senders, a)
		}
		if flows[a] == flowIn {
			receivers = append(receivers, a)
		}
	}
	for _, s := range senders {
		for _, dst := range append(append([]model.Source(nil), receivers...), bothAgents...) {
			if s != dst {
				rules = append(rules, fmt.Sprintf("%s -> %s", s, dst))
			}
		}
	}
	for _, s := range bothAgents {
		for _, dst := range receivers {
			if s != dst {
				rules = append(rules, fmt.Sprintf("%s -> %s", s, dst))
			}
		}
	}

	if len(rules) == 0 {
		return []string{"none"}
	}
	return rules
}

type ruleEditAction struct {
	Done    bool
	Apply   bool
	Inherit bool
	Rules   []string
}

func (e *ruleEditor) Update(msg tea.KeyMsg) ruleEditAction {
	switch msg.String() {
	case "esc", "q":
		return ruleEditAction{Done: true, Apply: false}
	case "up", "k":
		if e.cursor > 0 {
			e.cursor--
		}
	case "down", "j":
		if e.cursor < e.totalRows()-1 {
			e.cursor++
		}
	case " ", "right", "l":
		if e.cursor >= len(e.presets) && e.cursor < e.applyRowIdx() {
			a := e.agents[e.cursor-len(e.presets)]
			e.flows[a] = (e.flows[a] + 1) % 4
		}
	case "left", "h":
		if e.cursor >= len(e.presets) && e.cursor < e.applyRowIdx() {
			a := e.agents[e.cursor-len(e.presets)]
			e.flows[a] = (e.flows[a] + 3) % 4
		}
	case "enter":
		if e.cursor < len(e.presets) {
			p := e.presets[e.cursor]
			return ruleEditAction{Done: true, Apply: true, Inherit: p.Inherit, Rules: append([]string(nil), p.Rules...)}
		}
		// Pressing Enter on a custom agent row or on "Apply custom" applies the compiled rule.
		return ruleEditAction{Done: true, Apply: true, Rules: e.CompileCustomRules()}
	}
	return ruleEditAction{}
}

func (e *ruleEditor) View(home string) string {
	var b strings.Builder

	title := "Default sync rule (all projects without an override)"
	if e.targetPath != "" {
		title = "Sync rule for " + shortenHome(e.targetPath, home)
	}
	b.WriteString(styleHeader.Render(title) + "\n\n")

	b.WriteString(styleSection.Render("Quick presets (Enter to apply):") + "\n")
	for i, p := range e.presets {
		prefix := "  "
		if i == e.cursor {
			prefix = "▸ "
		}
		ruleHint := ""
		if len(p.Rules) > 0 {
			ruleHint = "  " + styleMuted.Render("("+strings.Join(p.Rules, ", ")+")")
		}
		line := prefix + p.Label + ruleHint
		if i == e.cursor {
			line = styleCursor.Render(" " + prefix + p.Label + " ")
			if len(p.Rules) > 0 {
				line += " " + styleBadge.Render("("+strings.Join(p.Rules, ", ")+")")
			}
		}
		b.WriteString(line + "\n")
	}

	b.WriteString("\n" + styleSection.Render("Custom per-agent flow (Space / ← / → to cycle):") + "\n")
	for i, a := range e.agents {
		row := len(e.presets) + i
		f := e.flows[a]
		tag := "[" + f.String() + "]"
		if f == flowOff {
			tag = styleFlowOff.Render(tag)
		} else {
			tag = styleFlowOn.Render(tag)
		}
		prefix := "  "
		if row == e.cursor {
			prefix = "▸ "
		}
		line := fmt.Sprintf("%s%s %-10s %s", prefix, tag, a, styleMuted.Render(f.Description()))
		if row == e.cursor {
			line = styleCursor.Render(fmt.Sprintf(" ▸ [%s] %-10s %s ", f.String(), a, f.Description()))
		}
		b.WriteString(line + "\n")
	}

	compiled := strings.Join(e.CompileCustomRules(), ", ")
	applyLine := fmt.Sprintf("  Apply custom rule -> %s", compiled)
	if e.cursor == e.applyRowIdx() {
		applyLine = styleCursor.Render(fmt.Sprintf(" ▸ Apply custom rule -> %s ", compiled))
	} else {
		applyLine = styleSelected.Render(applyLine)
	}
	b.WriteString("\n" + applyLine + "\n\n")
	b.WriteString(styleHelp.Render("↑/↓ move • space/←/→ cycle agent flow • enter apply • esc cancel"))

	return styleModalBox.Render(b.String()) + "\n"
}
