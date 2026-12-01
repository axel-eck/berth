package ui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Confirm is the card that puts an agent's request to run on a guarded
// host to the person. It opens on No, and yes takes moving to it: the
// card takes the focus from whatever was being typed, so no single
// keystroke may mean yes.
type Confirm struct {
	who, alias, command string
	env                 *environment
	frame               Model // for the palette and the frame drawing
	yes                 bool
	armed               bool
	done                bool
	width, height       int
}

// confirmGrace is how long the card ignores keys after it appears: the
// tail of a sentence typed into the pane it covered is not an answer.
const confirmGrace = 400 * time.Millisecond

type confirmArmedMsg struct{}

// NewConfirm builds the card. alias is "" when the host could not be read
// off the command; env is the environment name ("prod").
func NewConfirm(pal Palette, who, alias, env, command string) Confirm {
	return Confirm{who: who, alias: alias, command: command, env: environments[env], frame: Model{pal: pal, st: newStyles(pal)}}
}

// Allowed is the answer once the program has ended. No unless yes was
// chosen and confirmed.
func (c Confirm) Allowed() bool { return c.done && c.yes }

func (c Confirm) Init() tea.Cmd {
	return tea.Tick(confirmGrace, func(time.Time) tea.Msg { return confirmArmedMsg{} })
}

func (c Confirm) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		c.width, c.height = msg.Width, msg.Height
	case confirmArmedMsg:
		c.armed = true
	case tea.KeyPressMsg:
		if !c.armed {
			return c, nil
		}
		switch msg.String() {
		case "left", "right", "tab", "shift+tab", "h", "l":
			c.yes = !c.yes
		case "enter":
			c.done = true
			return c, tea.Quit
		case "esc", "q", "n", "ctrl+c":
			c.yes, c.done = false, true
			return c, tea.Quit
		}
	}
	return c, nil
}

func (c Confirm) View() tea.View {
	v := tea.NewView(c.render())
	v.AltScreen = true
	v.WindowTitle = "berth"
	return v
}

func (c Confirm) render() string {
	if c.width < 24 || c.height < 8 {
		return ""
	}
	st := c.frame.st
	w := min(c.width, 76)
	inner := w - 4
	title, border := "berth", c.frame.pal.Border
	var ask []string
	switch {
	case c.alias == "":
		ask = []string{st.title.Render(c.who) + " asks to run a command on a host berth", "cannot read off the line. It may be production."}
	case c.env != nil:
		title, border = c.env.Label+" · "+c.alias, c.env.Color
		tag := lipgloss.NewStyle().Foreground(c.env.Color).Bold(true).Render(c.env.Name)
		ask = []string{st.title.Render(c.who) + " asks to run a command on " + st.title.Render(c.alias) + ",", "which is tagged " + tag + "."}
	default:
		title = c.alias
		ask = []string{st.title.Render(c.who) + " asks to run a command on " + st.title.Render(c.alias) + "."}
	}
	lines := []string{""}
	for _, l := range ask {
		lines = append(lines, "  "+l)
	}
	lines = append(lines, "")
	// The whole line the agent wants to run, since the answer covers all of it.
	shown := strings.Split(ansi.Hardwrap(c.command, inner-6, true), "\n")
	room := max(1, min(c.height, 16)-2-len(lines)-5)
	if len(shown) > room {
		shown = shown[:room]
		shown[room-1] = ansi.Truncate(shown[room-1], inner-7, "") + "…"
	}
	for i, l := range shown {
		prompt := "  "
		if i == 0 {
			prompt = "$ "
		}
		lines = append(lines, "  "+st.muted.Render(prompt)+st.hint.Render(l))
	}
	no, yes := "  No  ", "  Yes  "
	if c.yes {
		no, yes = st.muted.Render(no), st.sel.Render(yes)
	} else {
		no, yes = st.sel.Render(no), st.muted.Render(yes)
	}
	hint := st.accent.Render("←/→") + st.muted.Render(" choose   ") + st.accent.Render("enter") + st.muted.Render(" confirm   ") + st.accent.Render("esc") + st.muted.Render(" no")
	lines = append(lines, "", "  Allow it?   "+no+"  "+yes, "", "  "+hint)
	card := c.frame.frameColored(title, lines, w, min(c.height, len(lines)+3), border)
	return lipgloss.Place(c.width, c.height, lipgloss.Center, lipgloss.Center, card)
}
