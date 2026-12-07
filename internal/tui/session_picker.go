package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mirza-src/agentsync/internal/model"
)

type SessionPickResult struct {
	Selected bool
	Session  model.Session
}

type sessionPickerModel struct {
	title     string
	all       []model.Session
	filtered  []model.Session
	cursor    int
	offset    int
	height    int
	home      string
	filtering bool
	filter    string
	picked    *model.Session
}

// PickSession opens an interactive TUI list to choose a session across all registered providers.
func PickSession(title string, sessions []model.Session) (SessionPickResult, error) {
	home, _ := os.UserHomeDir()
	m := &sessionPickerModel{
		title:    title,
		all:      sessions,
		filtered: sessions,
		height:   20,
		home:     home,
	}
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return SessionPickResult{}, err
	}
	fm := final.(*sessionPickerModel)
	if fm.picked == nil {
		return SessionPickResult{Selected: false}, nil
	}
	return SessionPickResult{Selected: true, Session: *fm.picked}, nil
}

func (m *sessionPickerModel) applyFilter() {
	if m.filter == "" {
		m.filtered = m.all
	} else {
		q := strings.ToLower(m.filter)
		var out []model.Session
		for _, s := range m.all {
			hay := strings.ToLower(fmt.Sprintf("%s %s %s %s", s.Source, s.ID, s.Title, s.Workspace))
			if strings.Contains(hay, q) {
				out = append(out, s)
			}
		}
		m.filtered = out
	}
	if m.cursor >= len(m.filtered) {
		m.cursor = max(0, len(m.filtered)-1)
	}
	m.offset = 0
}

func (m *sessionPickerModel) Init() tea.Cmd { return nil }

func (m *sessionPickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.height = msg.Height - 6
		if m.height < 6 {
			m.height = 6
		}
	case tea.KeyMsg:
		if m.filtering {
			switch msg.String() {
			case "esc":
				m.filtering = false
				m.filter = ""
				m.applyFilter()
			case "enter":
				m.filtering = false
			case "backspace":
				if len(m.filter) > 0 {
					m.filter = m.filter[:len(m.filter)-1]
					m.applyFilter()
				}
			default:
				if len(msg.Runes) > 0 {
					m.filter += string(msg.Runes)
					m.applyFilter()
				}
			}
			return m, nil
		}

		switch msg.String() {
		case "ctrl+c", "q", "esc":
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.filtered)-1 {
				m.cursor++
			}
		case "/":
			m.filtering = true
		case "enter":
			if m.cursor >= 0 && m.cursor < len(m.filtered) {
				s := m.filtered[m.cursor]
				m.picked = &s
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

func (m *sessionPickerModel) View() string {
	var b strings.Builder
	b.WriteString(styleHeader.Render(m.title) + fmt.Sprintf("  (%d sessions)\n", len(m.filtered)))
	if m.filtering || m.filter != "" {
		b.WriteString(styleFilter.Render("Filter: "+m.filter) + "\n")
	}
	b.WriteString(strings.Repeat("─", 84) + "\n")

	if len(m.filtered) == 0 {
		b.WriteString(styleMuted.Render("  (no matching sessions)\n"))
	} else {
		end := min(len(m.filtered), m.offset+m.height)
		for i := m.offset; i < end; i++ {
			s := m.filtered[i]
			idShort := s.ID
			if len(idShort) > 8 {
				idShort = idShort[:8]
			}
			title := s.Title
			if len(title) > 38 {
				title = title[:35] + "..."
			}
			ws := shortenHome(s.Workspace, m.home)
			if len(ws) > 28 {
				ws = "..." + ws[len(ws)-25:]
			}
			age := humanAge(s.UpdatedAt)
			line := fmt.Sprintf("[%-6s] %-8s  %-38s  %-28s  %2dt %s", s.Source, idShort, title, ws, len(s.Turns), age)
			if i == m.cursor {
				line = styleCursor.Render(" " + line + " ")
			}
			b.WriteString(line + "\n")
		}
	}

	b.WriteString(strings.Repeat("─", 84) + "\n")
	b.WriteString(styleHelp.Render("↑/↓ move • / filter • enter select session • q cancel\n"))
	return b.String()
}

func humanAge(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
