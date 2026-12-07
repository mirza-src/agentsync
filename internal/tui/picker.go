package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/mirza-src/agentsync/internal/config"
	"github.com/mirza-src/agentsync/internal/model"
)

type treeNode struct {
	Path     string
	Name     string
	Depth    int
	HasChild bool
	Expanded bool
	Info     *model.ProjectInfo
}

type ProjectPickResult struct {
	Saved        bool
	AllProjects  bool
	DefaultRules []string
	Projects     []config.ProjectRule
}

type DirPickResult struct {
	Selected bool
	Path     string
}

var (
	styleHeader   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	styleCursor   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("57"))
	styleSelected = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)
	styleInherit  = lipgloss.NewStyle().Foreground(lipgloss.Color("36"))
	styleBadge    = lipgloss.NewStyle().Foreground(lipgloss.Color("117"))
	styleMuted    = lipgloss.NewStyle().Foreground(lipgloss.Color("242"))
	styleHelp     = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	styleFilter   = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
)

type treePickerModel struct {
	title          string
	root           string
	multi          bool
	allProjects    bool
	discoveredOnly bool
	showHidden     bool

	discovered map[string]model.ProjectInfo
	expanded   map[string]bool
	selected   map[string]bool
	rules      map[string][]string // explicit per-dir rule overrides
	defRules   []string
	agents     []model.Source
	resolveFn  func([]string) [][2]model.Source
	editor     *ruleEditor

	nodes  []treeNode
	cursor int
	offset int
	height int

	filtering bool
	filter    string

	saved    bool
	canceled bool
	picked   string
}

// PickProjects runs the interactive hierarchical directory tree picker to configure
// synced projects and per-directory multi-agent sync rules.
func PickProjects(root string, discovered []model.ProjectInfo, allProjects bool, defaultRules []string, current []config.ProjectRule, agents []model.Source, resolveFn func([]string) [][2]model.Source) (ProjectPickResult, error) {
	m := newTreePicker("Select projects & sync rules", root, discovered, true, allProjects, defaultRules, current, agents, resolveFn)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return ProjectPickResult{}, err
	}
	fm := final.(*treePickerModel)
	if !fm.saved {
		return ProjectPickResult{Saved: false}, nil
	}
	byPath := make(map[string]config.ProjectRule)
	for path := range fm.selected {
		byPath[path] = config.ProjectRule{Path: path, Rules: fm.rules[path]}
	}
	for path, r := range fm.rules {
		if len(r) == 0 {
			continue
		}
		if cur, ok := byPath[path]; ok {
			cur.Rules = r
			byPath[path] = cur
		} else {
			byPath[path] = config.ProjectRule{Path: path, Rules: r}
		}
	}
	out := make([]config.ProjectRule, 0, len(byPath))
	for _, pr := range byPath {
		out = append(out, pr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return ProjectPickResult{
		Saved:        true,
		AllProjects:  fm.allProjects,
		DefaultRules: fm.defRules,
		Projects:     out,
	}, nil
}

// PickDirectory runs the hierarchical directory tree picker in single-select mode
// (used by `agentsync move` to choose the destination project directory).
func PickDirectory(title, root string, discovered []model.ProjectInfo, initialHighlight string) (DirPickResult, error) {
	var init []config.ProjectRule
	if initialHighlight != "" {
		init = []config.ProjectRule{{Path: initialHighlight}}
	}
	m := newTreePicker(title, root, discovered, false, false, nil, init, nil, nil)
	if initialHighlight != "" {
		m.expandAncestors(initialHighlight)
		m.rebuild()
		for i, n := range m.nodes {
			if n.Path == filepath.Clean(initialHighlight) {
				m.cursor = i
				break
			}
		}
	}
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return DirPickResult{}, err
	}
	fm := final.(*treePickerModel)
	if fm.canceled || fm.picked == "" {
		return DirPickResult{Selected: false}, nil
	}
	return DirPickResult{Selected: true, Path: fm.picked}, nil
}

func newTreePicker(title, root string, discovered []model.ProjectInfo, multi, allProjects bool, defaultRules []string, current []config.ProjectRule, agents []model.Source, resolveFn func([]string) [][2]model.Source) *treePickerModel {
	if root == "" {
		root, _ = os.UserHomeDir()
	}
	root = filepath.Clean(root)

	discMap := make(map[string]model.ProjectInfo, len(discovered))
	for _, d := range discovered {
		discMap[filepath.Clean(d.Path)] = d
	}
	if len(defaultRules) == 0 {
		defaultRules = []string{"* <-> *"}
	}
	if len(agents) == 0 {
		agents = []model.Source{model.SourceClaude, model.SourceAgy}
	}

	m := &treePickerModel{
		title:       title,
		root:        root,
		multi:       multi,
		allProjects: allProjects,
		discovered:  discMap,
		expanded:    map[string]bool{root: true},
		selected:    make(map[string]bool),
		rules:       make(map[string][]string),
		defRules:    append([]string(nil), defaultRules...),
		agents:      agents,
		resolveFn:   resolveFn,
		height:      24,
	}

	for _, c := range current {
		clean := filepath.Clean(c.Path)
		if multi {
			m.selected[clean] = true
			if len(c.Rules) > 0 {
				m.rules[clean] = append([]string(nil), c.Rules...)
			}
		}
		m.expandAncestors(clean)
	}
	for p := range discMap {
		m.expandAncestors(p)
	}

	m.rebuild()
	return m
}

func (m *treePickerModel) expandAncestors(target string) {
	target = filepath.Clean(target)
	if !strings.HasPrefix(target, m.root) {
		return
	}
	cur := filepath.Dir(target)
	for cur != "" && len(cur) >= len(m.root) {
		m.expanded[cur] = true
		if cur == m.root {
			break
		}
		next := filepath.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
}

func (m *treePickerModel) rebuild() {
	var curPath string
	if m.cursor >= 0 && m.cursor < len(m.nodes) {
		curPath = m.nodes[m.cursor].Path
	}

	m.nodes = nil
	if m.discoveredOnly {
		paths := make([]string, 0, len(m.discovered))
		for p := range m.discovered {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			if m.filter != "" && !strings.Contains(strings.ToLower(p), strings.ToLower(m.filter)) {
				continue
			}
			info := m.discovered[p]
			m.nodes = append(m.nodes, treeNode{
				Path: p,
				Name: shortenHome(p, m.root),
				Info: &info,
			})
		}
	} else {
		m.walkTree(m.root, 0)
	}

	if len(m.nodes) == 0 {
		m.cursor = 0
		return
	}
	if curPath != "" {
		for i, n := range m.nodes {
			if n.Path == curPath {
				m.cursor = i
				return
			}
		}
	}
	if m.cursor >= len(m.nodes) {
		m.cursor = len(m.nodes) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *treePickerModel) walkTree(dir string, depth int) {
	name := filepath.Base(dir)
	if dir == m.root {
		name = shortenHome(dir, m.root)
	}

	children := m.listSubdirs(dir)
	var infoPtr *model.ProjectInfo
	if info, ok := m.discovered[dir]; ok {
		cp := info
		infoPtr = &cp
	}

	matchFilter := m.filter == "" || strings.Contains(strings.ToLower(dir), strings.ToLower(m.filter))
	expanded := m.expanded[dir] || (m.filter != "" && depth < 3)

	if matchFilter {
		m.nodes = append(m.nodes, treeNode{
			Path:     dir,
			Name:     name,
			Depth:    depth,
			HasChild: len(children) > 0,
			Expanded: expanded,
			Info:     infoPtr,
		})
	}

	if expanded && depth < 8 {
		for _, child := range children {
			m.walkTree(child, depth+1)
		}
	}
}

func (m *treePickerModel) listSubdirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() {
			continue
		}
		if name == ".git" || name == "node_modules" || name == "vendor" || name == ".direnv" || name == ".devenv" {
			continue
		}
		full := filepath.Join(dir, name)
		if strings.HasPrefix(name, ".") && !m.showHidden {
			// Always show hidden dirs that have discovered agent sessions (e.g. ~/.dotfiles).
			if !m.hasDiscoveredUnder(full) {
				continue
			}
		}
		out = append(out, full)
	}
	sort.Strings(out)
	return out
}

func (m *treePickerModel) hasDiscoveredUnder(prefix string) bool {
	if _, ok := m.discovered[prefix]; ok {
		return true
	}
	sep := prefix + string(os.PathSeparator)
	for p := range m.discovered {
		if strings.HasPrefix(p, sep) {
			return true
		}
	}
	return false
}

func (m *treePickerModel) isInheritedSelected(path string) bool {
	if m.selected[path] {
		return false
	}
	for sel := range m.selected {
		if strings.HasPrefix(path, sel+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func (m *treePickerModel) Init() tea.Cmd { return nil }

func (m *treePickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.height = msg.Height - 7
		if m.height < 6 {
			m.height = 6
		}
	case tea.KeyMsg:
		if m.editor != nil {
			act := m.editor.Update(msg)
			if act.Done {
				if act.Apply {
					if m.editor.targetPath == "" {
						m.defRules = act.Rules
					} else if act.Inherit {
						delete(m.rules, m.editor.targetPath)
					} else {
						m.rules[m.editor.targetPath] = act.Rules
					}
				}
				m.editor = nil
			}
			return m, nil
		}
		if m.filtering {
			switch msg.String() {
			case "esc":
				m.filtering = false
				m.filter = ""
				m.rebuild()
			case "enter":
				m.filtering = false
			case "backspace":
				if len(m.filter) > 0 {
					m.filter = m.filter[:len(m.filter)-1]
					m.rebuild()
				}
			default:
				if len(msg.Runes) > 0 {
					m.filter += string(msg.Runes)
					m.rebuild()
				}
			}
			return m, nil
		}

		switch msg.String() {
		case "ctrl+c", "q", "esc":
			m.canceled = true
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.nodes)-1 {
				m.cursor++
			}
		case "pgup":
			m.cursor -= m.height / 2
			if m.cursor < 0 {
				m.cursor = 0
			}
		case "pgdown":
			m.cursor += m.height / 2
			if m.cursor >= len(m.nodes) {
				m.cursor = max(0, len(m.nodes)-1)
			}
		case "right", "l":
			if m.cursor < len(m.nodes) && !m.discoveredOnly {
				n := m.nodes[m.cursor]
				if n.HasChild && !m.expanded[n.Path] {
					m.expanded[n.Path] = true
					m.rebuild()
				} else if n.HasChild && m.cursor+1 < len(m.nodes) {
					m.cursor++
				}
			}
		case "left", "h":
			if m.cursor < len(m.nodes) && !m.discoveredOnly {
				n := m.nodes[m.cursor]
				if m.expanded[n.Path] && n.Path != m.root {
					m.expanded[n.Path] = false
					m.rebuild()
				} else if n.Path != m.root {
					parent := filepath.Dir(n.Path)
					for i, pn := range m.nodes {
						if pn.Path == parent {
							m.cursor = i
							break
						}
					}
				}
			}
		case " ":
			if m.multi && m.cursor < len(m.nodes) {
				p := m.nodes[m.cursor].Path
				if m.selected[p] {
					delete(m.selected, p)
				} else {
					m.selected[p] = true
					m.allProjects = false
				}
			}
		case "a":
			if m.multi {
				m.allProjects = !m.allProjects
			}
		case "r":
			if m.multi && m.cursor < len(m.nodes) {
				p := m.nodes[m.cursor].Path
				m.openRuleEditor(p)
			}
		case "R":
			if m.multi {
				m.openRuleEditor("")
			}
		case "d":
			m.discoveredOnly = !m.discoveredOnly
			m.rebuild()
		case ".":
			m.showHidden = !m.showHidden
			m.rebuild()
		case "/":
			m.filtering = true
		case "s", "ctrl+s":
			if m.multi {
				m.saved = true
				return m, tea.Quit
			}
		case "enter":
			if m.multi {
				if m.cursor < len(m.nodes) && !m.discoveredOnly && m.nodes[m.cursor].HasChild {
					p := m.nodes[m.cursor].Path
					m.expanded[p] = !m.expanded[p]
					m.rebuild()
				}
			} else if m.cursor < len(m.nodes) {
				m.picked = m.nodes[m.cursor].Path
				m.saved = true
				return m, tea.Quit
			}
		}
	}

	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+m.height {
		m.offset = m.cursor - m.height + 1
	}
	return m, nil
}

func (m *treePickerModel) View() string {
	if m.editor != nil {
		return m.editor.View(m.root)
	}
	var b strings.Builder

	// Header
	header := styleHeader.Render(m.title)
	if m.multi {
		mode := styleSelected.Render("ALL PROJECTS")
		if !m.allProjects {
			mode = styleFilter.Render(fmt.Sprintf("SELECTED (%d)", len(m.selected)))
		}
		header += "   " + mode + "   " + styleBadge.Render("default: "+strings.Join(m.defRules, ", "))
	}
	if m.discoveredOnly {
		header += "   " + styleBadge.Render("[discovered projects]")
	}
	b.WriteString(header + "\n")

	if m.filtering || m.filter != "" {
		b.WriteString(styleFilter.Render("Filter: "+m.filter) + "\n")
	} else {
		b.WriteString(styleMuted.Render("Root: "+m.root) + "\n")
	}
	b.WriteString(strings.Repeat("─", 80) + "\n")

	if len(m.nodes) == 0 {
		b.WriteString(styleMuted.Render("  (no matching directories)\n"))
	} else {
		end := min(len(m.nodes), m.offset+m.height)
		for i := m.offset; i < end; i++ {
			n := m.nodes[i]
			indent := strings.Repeat("  ", n.Depth)
			arrow := "  "
			if !m.discoveredOnly && n.HasChild {
				if n.Expanded {
					arrow = "▾ "
				} else {
					arrow = "▸ "
				}
			}

			check := ""
			if m.multi {
				switch {
				case m.allProjects:
					check = styleMuted.Render("[*] ")
				case m.selected[n.Path]:
					check = styleSelected.Render("[x] ")
				case m.isInheritedSelected(n.Path):
					check = styleInherit.Render("[·] ")
				default:
					check = "[ ] "
				}
			}

			badge := formatProjectBadge(n.Info)
			line := fmt.Sprintf("%s%s%s%s", indent, arrow, check, n.Name)
			if badge != "" {
				line += " " + styleBadge.Render(badge)
			}
			if m.multi {
				if r, ok := m.rules[n.Path]; ok && len(r) > 0 {
					line += " " + styleSelected.Render("{"+strings.Join(r, ", ")+"}")
				} else if inh := m.inheritedRule(n.Path); len(inh) > 0 {
					line += " " + styleInherit.Render("{· "+strings.Join(inh, ", ")+"}")
				}
			}
			if i == m.cursor {
				line = styleCursor.Render(" " + line + " ")
			}
			b.WriteString(line + "\n")
		}
	}

	b.WriteString(strings.Repeat("─", 80) + "\n")
	if m.multi {
		b.WriteString(styleHelp.Render("↑/↓ move • →/← expand • space toggle • r edit rule • R default rule • a all/sel • d disc • . hidden • / filter • s save • q quit\n"))
	} else {
		b.WriteString(styleHelp.Render("↑/↓ move • →/← expand/collapse • d discovered • . hidden • / filter • enter select dir • q cancel\n"))
	}
	return b.String()
}

func (m *treePickerModel) openRuleEditor(path string) {
	var curRules []string
	var inheritRef string
	if path == "" {
		curRules = m.defRules
	} else {
		curRules = m.rules[path]
		if inh := m.inheritedRule(path); len(inh) > 0 {
			inheritRef = strings.Join(inh, ", ")
		} else {
			inheritRef = strings.Join(m.defRules, ", ")
		}
	}
	effective := curRules
	if len(effective) == 0 {
		if inh := m.inheritedRule(path); len(inh) > 0 {
			effective = inh
		} else {
			effective = m.defRules
		}
	}
	var pairs [][2]model.Source
	if m.resolveFn != nil {
		pairs = m.resolveFn(effective)
	}
	m.editor = newRuleEditor(path, inheritRef, m.agents, curRules, pairs)
}

func (m *treePickerModel) inheritedRule(path string) []string {
	bestLen := -1
	var best []string
	for p, r := range m.rules {
		if len(r) == 0 || p == path {
			continue
		}
		if strings.HasPrefix(path, p+string(os.PathSeparator)) && len(p) > bestLen {
			bestLen = len(p)
			best = r
		}
	}
	return best
}

func formatProjectBadge(info *model.ProjectInfo) string {
	if info == nil {
		return ""
	}
	var parts []string
	if len(info.Counts) > 0 {
		keys := make([]string, 0, len(info.Counts))
		for k := range info.Counts {
			keys = append(keys, string(k))
		}
		sort.Strings(keys)
		for _, k := range keys {
			if c := info.Counts[model.Source(k)]; c > 0 {
				parts = append(parts, fmt.Sprintf("%s:%d", k, c))
			}
		}
	} else {
		if info.ClaudeCount > 0 {
			parts = append(parts, fmt.Sprintf("claude:%d", info.ClaudeCount))
		}
		if info.AgyCount > 0 {
			parts = append(parts, fmt.Sprintf("agy:%d", info.AgyCount))
		}
	}
	if info.HasMemory {
		parts = append(parts, "mem")
	}
	if info.HasSkills {
		parts = append(parts, "skills")
	}
	if len(parts) == 0 {
		return ""
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func shortenHome(path, home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+string(os.PathSeparator)) {
		return "~" + path[len(home):]
	}
	return path
}
