package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Secret is the card that asks the person for a value an agent needs on a
// host but must not see: what is typed or pasted here is only ever drawn
// as dots, and the caller sends it to the host itself.
type Secret struct {
	who, alias, dest, how, note string
	env                         *environment
	frame                       Model // for the palette and the frame drawing
	value                       []rune
	oneLine                     bool
	warn                        string
	armed, done, sent           bool
	width, height               int
}

// NewSecret builds the card. who is "" when the person started it
// themselves; dest is the remote path, how what happens to it there, note
// what the asker says the value is. oneLine refuses a pasted line break.
func NewSecret(pal Palette, who, alias, env, dest, how, note string, oneLine bool) Secret {
	return Secret{who: who, alias: alias, dest: plain(dest), how: how, note: plain(note), oneLine: oneLine,
		env: environments[env], frame: Model{pal: pal, st: newStyles(pal)}}
}

// plain is s on one line with nothing a terminal would act on: these
// strings come from the asker.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, ansi.Strip(s))
	return strings.Join(strings.Fields(s), " ")
}

// Value is what was entered, and whether the person sent it.
func (s Secret) Value() (string, bool) { return string(s.value), s.done && s.sent }

func (s Secret) Init() tea.Cmd {
	return tea.Tick(confirmGrace, func(time.Time) tea.Msg { return confirmArmedMsg{} })
}

func (s Secret) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
	case confirmArmedMsg:
		s.armed = true
	case tea.PasteMsg:
		if !s.armed {
			return s, nil
		}
		// A copied value usually drags its line end along.
		text := strings.TrimRight(strings.ReplaceAll(msg.Content, "\r\n", "\n"), "\r\n")
		text = strings.ReplaceAll(text, "\r", "\n")
		if s.oneLine && strings.Contains(text, "\n") {
			s.warn = fmt.Sprintf("that paste had %d lines: one line only here", strings.Count(text, "\n")+1)
			return s, nil
		}
		s.warn = ""
		s.value = append(s.value, []rune(text)...)
	case tea.KeyPressMsg:
		if !s.armed {
			return s, nil
		}
		switch msg.String() {
		case "enter":
			if len(s.value) == 0 {
				s.warn = "nothing entered yet"
				return s, nil
			}
			s.done, s.sent = true, true
			return s, tea.Quit
		case "esc", "ctrl+c":
			s.value, s.done = nil, true
			return s, tea.Quit
		case "backspace":
			if n := len(s.value); n > 0 {
				s.value = s.value[:n-1]
			}
		case "ctrl+u":
			s.value = nil
		default:
			if msg.Text != "" {
				s.warn = ""
				s.value = append(s.value, []rune(msg.Text)...)
			}
		}
	}
	return s, nil
}

func (s Secret) View() tea.View {
	v := tea.NewView(s.render())
	v.AltScreen = true
	v.WindowTitle = "berth"
	return v
}

func (s Secret) render() string {
	if s.width < 24 || s.height < 8 {
		return ""
	}
	st := s.frame.st
	w := min(s.width, 76)
	inner := w - 4
	title, border := "secret · "+s.alias, s.frame.pal.Border
	host := st.title.Render(s.alias)
	if s.env != nil {
		title, border = s.env.Label+" · "+s.alias, s.env.Color
		host += " (" + lipgloss.NewStyle().Foreground(s.env.Color).Bold(true).Render(s.env.Name) + ")"
	}
	ask := "A secret to write on " + host + "."
	if s.who != "" {
		ask = st.title.Render(s.who) + " needs a secret written on " + host + "."
	}
	lines := []string{"", "  " + ask, ""}
	lines = append(lines, "  "+st.muted.Render("→ ")+st.hint.Render(ansi.Truncate(s.dest, inner-6, "…")))
	lines = append(lines, "    "+st.muted.Render(s.how))
	if s.note != "" {
		for _, l := range strings.Split(ansi.Wordwrap("“"+s.note+"”", inner-6, ""), "\n")[:1] {
			lines = append(lines, "    "+st.muted.Render(ansi.Truncate(l, inner-6, "…")))
		}
	}
	n := len(s.value)
	dots := strings.Repeat("•", min(n, inner-34))
	count := ""
	switch nl := strings.Count(string(s.value), "\n"); {
	case nl > 0:
		count = fmt.Sprintf("%d characters, %d lines", n, nl+1)
	case n > 0:
		count = fmt.Sprintf("%d characters", n)
	}
	lines = append(lines, "", "  "+st.accent.Render("secret ")+dots+st.accent.Render("▏")+" "+st.muted.Render(count))
	status := st.muted.Render("It goes from this card to the host. The asker never sees it.")
	if s.who == "" {
		status = st.muted.Render("It goes from this card to the host, and nowhere else.")
	}
	if s.warn != "" {
		status = st.warn.Render(s.warn)
	}
	hint := st.accent.Render("enter") + st.muted.Render(" send   ") + st.accent.Render("ctrl+u") + st.muted.Render(" clear   ") + st.accent.Render("esc") + st.muted.Render(" cancel")
	lines = append(lines, "", "  "+status, "", "  "+hint)
	card := s.frame.frameColored(title, lines, w, min(s.height, len(lines)+3), border)
	return lipgloss.Place(s.width, s.height, lipgloss.Center, lipgloss.Center, card)
}
