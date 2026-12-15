package ui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/axel-eck/berth/internal/probe"
	"github.com/axel-eck/berth/internal/session"
	"github.com/axel-eck/berth/internal/slosh"
)

type stepState int

const (
	stepPending stepState = iota
	stepActive
	stepDone
	stepFailed
)

type stepView struct {
	state  stepState
	text   string
	detail string
	attn   bool
}

type note struct {
	text string
	warn bool
}

// connect is the screen between pressing enter and getting a shell, or,
// for a control master, between pressing M and the socket being up.
type connect struct {
	alias  string
	master bool
	socket string
	opts   session.Options
	sess   *session.Session
	// waiting: ssh has not been started because the FIDO key the host
	// will sign with is not plugged in. seq tells a late poll result from
	// the launch it belongs to.
	waiting   bool
	seq       int
	steps     [4]stepView
	notes     []note
	prompt    *session.Event
	input     textinput.Model
	frame     int
	failed    string
	handedOff bool
	closeIn   int // seconds left before a failed single-connection run closes its pane
}

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func newConnect(alias string, pal Palette) *connect {
	ti := textinput.New()
	ti.Prompt = ""
	ti.SetVirtualCursor(true)
	st := textinput.DefaultDarkStyles()
	st.Cursor.Color = pal.Accent
	ti.SetStyles(st)
	c := &connect{alias: alias, input: ti}
	c.resetSteps()
	return c
}

// resetSteps is the card before ssh has said anything.
func (c *connect) resetSteps() {
	c.steps[session.StepConnect] = stepView{state: stepActive, text: "connecting"}
	c.steps[session.StepHostKey] = stepView{text: "host key"}
	c.steps[session.StepAuth] = stepView{text: "authentication"}
	if c.master {
		c.steps[session.StepSession] = stepView{text: "background master"}
	} else {
		c.steps[session.StepSession] = stepView{text: "shell"}
	}
}

// newMaster is the card for a control master: same steps, no shell.
func newMaster(alias, socket string, pal Palette) *connect {
	c := newConnect(alias, pal)
	c.master, c.socket = true, socket
	c.resetSteps()
	return c
}

type sessionStartedMsg struct {
	sess *session.Session
	err  error
}
type sessionEventMsg struct{ ev session.Event }
type sessionEndedMsg struct {
	alias   string
	elapsed time.Duration
	code    int
	endedBy string // why berth killed ssh, if it did
}
type spinMsg struct{}
type countdownMsg struct{}
type tokenMsg struct {
	seq     int
	present bool
}

// tokenCheckCmd looks for a plugged-in security key after a delay: once
// before ssh starts, then every so often while the card asks for it.
func tokenCheckCmd(seq int, after time.Duration) tea.Cmd {
	return func() tea.Msg {
		time.Sleep(after)
		return tokenMsg{seq, probe.TokenPresent()}
	}
}

type splashMsg struct{}

func splashTick() tea.Cmd {
	return tea.Tick(splashFrame, func(time.Time) tea.Msg { return splashMsg{} })
}

func countdownCmd() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return countdownMsg{} })
}

func startSessionCmd(alias string, cols, rows int, opts session.Options) tea.Cmd {
	return func() tea.Msg {
		s, err := session.Start(alias, cols, rows, opts)
		return sessionStartedMsg{s, err}
	}
}

func waitEventCmd(s *session.Session) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-s.Events
		if !ok {
			return nil
		}
		return sessionEventMsg{ev}
	}
}

func spinCmd() tea.Cmd {
	return tea.Tick(110*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

func (c *connect) apply(ev session.Event) {
	switch ev.Kind {
	case session.EvStep:
		for i := range c.steps {
			if session.Step(i) < ev.Step && c.steps[i].state != stepFailed {
				c.steps[i].state = stepDone
			}
		}
		st := &c.steps[ev.Step]
		st.text, st.attn = ev.Text, ev.Attn
		if ev.Detail != "" {
			st.detail = ev.Detail
		}
		if ev.Done {
			st.state = stepDone
			st.attn = false
			if int(ev.Step)+1 < len(c.steps) && c.steps[ev.Step+1].state == stepPending {
				c.steps[ev.Step+1].state = stepActive
			}
		} else {
			st.state = stepActive
		}
	case session.EvNote:
		c.notes = append(c.notes, note{ev.Text, ev.Warn})
		if len(c.notes) > 6 {
			c.notes = c.notes[1:]
		}
	case session.EvPrompt:
		ev := ev
		c.prompt = &ev
		c.input.Reset()
		if ev.Secret {
			c.input.EchoMode = textinput.EchoPassword
			c.input.EchoCharacter = '•'
		} else {
			c.input.EchoMode = textinput.EchoNormal
		}
		c.steps[ev.Step].state = stepActive
		c.steps[ev.Step].attn = true
		c.steps[ev.Step].text = ev.Text
		if ev.Detail != "" {
			c.steps[ev.Step].detail = ev.Detail
		}
	case session.EvExit:
		c.failed = "ssh exited"
		if ev.Err != nil {
			c.failed = ev.Err.Error()
		}
		c.prompt = nil
		for i := range c.steps {
			if c.steps[i].state == stepActive {
				c.steps[i].state = stepFailed
				c.steps[i].attn = false
			}
		}
	}
}

// connectLines draws the card. w is the content width available.
func (m Model) connectLines(w int) []string {
	c := m.conn
	var lines []string
	h := m.byAlias(c.alias)
	lines = append(lines, "")
	if c.master {
		lines = append(lines, "  "+m.st.muted.Render("control master · ")+m.st.hint.Render(c.socket))
	}
	if h != nil {
		head := lipgloss.NewStyle().Bold(true).Render(h.target())
		if e := h.env(); e != nil {
			head = lipgloss.NewStyle().Foreground(e.Color).Bold(true).Reverse(true).Render(" "+e.Label+" ") + "  " + head
		}
		lines = append(lines, "  "+head)
		var meta []string
		if h.Comment != "" {
			meta = append(meta, h.Comment)
		}
		if len(h.Tags) > 0 {
			meta = append(meta, "#"+strings.Join(h.Tags, " #"))
		}
		if h.Eff != nil {
			meta = append(meta, h.authSummary())
		}
		if len(meta) > 0 {
			lines = append(lines, "  "+m.st.muted.Render(strings.Join(meta, " · ")))
		}
	} else {
		lines = append(lines, "  "+lipgloss.NewStyle().Bold(true).Render(c.alias))
	}
	lines = append(lines, "")
	for _, st := range c.steps {
		var mark, text string
		switch st.state {
		case stepDone:
			mark, text = m.st.ok.Render("✓"), st.text
		case stepActive:
			mark = m.st.accent.Render(spinFrames[c.frame%len(spinFrames)])
			if st.attn {
				text = m.st.accent.Bold(true).Render(st.text)
			} else {
				text = st.text
			}
		case stepFailed:
			mark, text = m.st.warn.Render("✗"), m.st.warn.Render(st.text)
		default:
			mark, text = m.st.muted.Render("·"), m.st.muted.Render(st.text)
		}
		line := "  " + mark + " " + text
		if st.detail != "" && st.state != stepPending {
			line += "  " + m.st.muted.Render(st.detail)
		}
		lines = append(lines, line)
	}
	lines = append(lines, "")
	if p := c.prompt; p != nil {
		if p.Choice {
			for _, l := range p.Context {
				lines = append(lines, "  "+m.st.muted.Render(l))
			}
			lines = append(lines, "", "  "+m.st.accent.Render("y")+" trust and continue   "+m.st.accent.Render("n")+" abort")
		} else {
			// What ssh printed before asking, so a prompt is never a bare
			// field with nothing to judge it by.
			for _, l := range p.Context {
				lines = append(lines, "  "+m.st.muted.Render(l))
			}
			label := p.Text
			if p.Detail != "" {
				label += " · " + p.Detail
			}
			c.input.SetWidth(max(10, w-6-lipgloss.Width(label)))
			lines = append(lines, "  "+m.st.hint.Render(label)+"  "+c.input.View())
		}
		lines = append(lines, "")
	}
	for _, n := range c.notes {
		if n.warn {
			lines = append(lines, "  "+m.st.warn.Render("! "+n.text))
		} else {
			lines = append(lines, "  "+m.st.muted.Render(n.text))
		}
	}
	if len(c.notes) > 0 {
		lines = append(lines, "")
	}
	switch {
	case c.failed != "":
		back := " back"
		if m.exitAfter {
			back = fmt.Sprintf(" close   closing in %ds", c.closeIn)
		}
		lines = append(lines, "  "+m.st.warn.Render(c.failed), "", "  "+m.st.accent.Render("enter")+m.st.muted.Render(" retry   ")+m.st.accent.Render("esc")+m.st.muted.Render(back))
	case c.waiting:
		lines = append(lines, "  "+m.st.muted.Render("no security key plugged in · ssh starts when one is   ")+m.st.accent.Render("enter")+m.st.muted.Render(" try without   ")+m.st.accent.Render("esc")+m.st.muted.Render(" back"))
	case c.sess != nil:
		lines = append(lines, "  "+m.st.muted.Render(fmt.Sprintf("%s · esc cancels", c.sess.Elapsed())))
	}
	return lines
}

func (m Model) startConnect(alias string) (Model, tea.Cmd) {
	m.conn = newConnect(alias, m.pal)
	var opts session.Options
	// A production shell dies with the key: pulling the YubiKey is the
	// way to be sure nothing is left open.
	if e := m.envOf(alias); e != nil && e.Name == "prod" && probe.TokenCheckable() {
		opts.KeyGuard = probe.TokenPresent
	}
	return m.launch(opts)
}

// startMaster opens a control socket for alias at path, through the same
// card so touches and PINs are asked the same way.
func (m Model) startMaster(alias, path string) (Model, tea.Cmd) {
	m.conn = newMaster(alias, path, m.pal)
	return m.launch(session.Options{Args: probe.MasterArgs(path), Master: true})
}

// launch starts ssh for the card, unless the host will sign with a FIDO
// key and none is plugged in: then the card asks for the key and waits,
// instead of letting ssh fail with "signing failed" after the touch step.
func (m Model) launch(opts session.Options) (Model, tea.Cmd) {
	m.mode = modeConnect
	c := m.conn
	c.opts = opts
	c.seq++
	c.waiting = false
	c.resetSteps()
	if len(m.keyNames(c.alias)) > 0 && probe.TokenCheckable() {
		return m, tea.Batch(tokenCheckCmd(c.seq, 0), spinCmd())
	}
	return m.startSSH(true)
}

// resolve is probe.Resolve, a variable so tests need no ssh.
var resolve = probe.Resolve

// keyNames are the FIDO keys ssh will offer for alias. The list resolves
// its hosts in the background, and a card opened by `berth connect` or
// `berth master` is up before that answer: ssh is then asked on the spot,
// rather than reading "not resolved yet" as "no key".
func (m Model) keyNames(alias string) []string {
	if h := m.byAlias(alias); h != nil && h.Eff != nil {
		return h.securityKeyNames()
	}
	eff, err := resolve(alias)
	if err != nil {
		return nil
	}
	return (&Host{Eff: eff}).securityKeyNames()
}

// startSSH runs ssh. spin starts the spinner, which a launch that waited
// for the key already has running.
func (m Model) startSSH(spin bool) (Model, tea.Cmd) {
	c := m.conn
	c.waiting = false
	c.resetSteps()
	cols, rows := m.width, m.height
	if cols == 0 {
		cols, rows = 80, 24
	}
	cmds := []tea.Cmd{startSessionCmd(c.alias, cols, rows, c.opts)}
	if spin {
		cmds = append(cmds, spinCmd())
	}
	return m, tea.Batch(cmds...)
}

// askForToken turns the card into a request for the key, polling until it
// shows up.
func (m Model) askForToken() (Model, tea.Cmd) {
	c := m.conn
	if !c.waiting {
		c.waiting = true
		c.steps[session.StepConnect].state = stepPending
		keys := strings.Join(m.keyNames(c.alias), ", ")
		c.steps[session.StepAuth] = stepView{state: stepActive, text: "plug in your YubiKey", detail: keys, attn: true}
	}
	return m, tokenCheckCmd(c.seq, 700*time.Millisecond)
}

func (m Model) updateConnect(msg tea.Msg) (tea.Model, tea.Cmd) {
	c := m.conn
	switch msg := msg.(type) {
	case sessionStartedMsg:
		if msg.err != nil {
			c.failed = msg.err.Error()
			if m.exitAfter {
				c.closeIn = 8
				return m, countdownCmd()
			}
			return m, nil
		}
		c.sess = msg.sess
		return m, waitEventCmd(c.sess)
	case tokenMsg:
		if msg.seq != c.seq || c.sess != nil || c.failed != "" {
			return m, nil // from an earlier launch, or the wait was skipped
		}
		if msg.present {
			return m.startSSH(false)
		}
		return m.askForToken()
	case sessionEventMsg:
		if msg.ev.Text == "approve in your agent" {
			msg.ev.Text = "approve in " + m.agentName(c.alias)
		}
		c.apply(msg.ev)
		switch msg.ev.Kind {
		case session.EvReady:
			c.handedOff = true
			sess, started := c.sess, c.sess.Started
			var cue *session.Cue
			if e := m.envOf(c.alias); e != nil {
				cue = &session.Cue{Label: e.Label, Hex: e.Hex, Bg: e.Bg}
				if m.slosh != nil {
					// The pane's title says it too, from every other tab.
					m.slosh.SetPaneName(m.paneID, e.Label+" · "+c.alias)
					if e.Name == "prod" {
						m.signPane = m.openSign(e)
					}
				}
			}
			return m, tea.Exec(sess.Proxy(m.slosh != nil, cue), func(error) tea.Msg {
				return sessionEndedMsg{sess.Alias, time.Since(started).Round(time.Second), sess.ExitCode(), sess.EndedBy()}
			})
		case session.EvExit:
			if c.master && msg.ev.Err == nil {
				// ssh authenticated and forked: the socket is up.
				m.sockets[c.alias] = c.socket
				if m.exitAfter {
					m.summary = fmt.Sprintf("berth: %s · socket up at %s", c.alias, c.socket)
					return m, tea.Quit
				}
				m.conn = nil
				m.mode = modeList
				return m, tea.Batch(
					m.say("socket up: "+c.socket+" · Y copies ssh -S", false),
					socketCheckCmd(c.alias, c.socket),
					m.watchKey(),
				)
			}
			if m.exitAfter {
				c.closeIn = 8
				return m, countdownCmd()
			}
			return m, nil
		case session.EvPrompt:
			if !msg.ev.Choice {
				return m, tea.Batch(waitEventCmd(c.sess), c.input.Focus())
			}
		}
		return m, waitEventCmd(c.sess)
	case sessionEndedMsg:
		if m.slosh != nil && m.envOf(msg.alias) != nil {
			m.slosh.SetPaneName(m.paneID, "")
		}
		if m.signPane != 0 {
			m.slosh.Close(m.signPane)
			m.signPane = 0
		}
		if m.exitAfter {
			// Keep the card up for the last frame rather than flashing the list.
			m.summary = fmt.Sprintf("berth: %s · %s", msg.alias, msg.elapsed)
			if msg.endedBy != "" {
				m.summary += " · " + msg.endedBy
			}
			return m, tea.Quit
		}
		m.conn = nil
		m.mode = modeList
		text := fmt.Sprintf("%s: disconnected after %s", msg.alias, msg.elapsed)
		warn := msg.code != 0
		if msg.endedBy != "" {
			text = fmt.Sprintf("%s: %s, session closed after %s", msg.alias, msg.endedBy, msg.elapsed)
			warn = true
		} else if msg.code != 0 {
			text += fmt.Sprintf(" (exit %d)", msg.code)
		}
		cmds := []tea.Cmd{m.say(text, warn)}
		if h := m.byAlias(msg.alias); h != nil && h.Eff != nil && h.jump() == "" {
			h.Reach = reachProbing
			cmds = append(cmds, reachCmd(h.Alias, h.hostname(), h.port()))
		}
		return m, tea.Batch(cmds...)
	case countdownMsg:
		if c.failed == "" || !m.exitAfter {
			return m, nil
		}
		c.closeIn--
		if c.closeIn <= 0 {
			return m, tea.Quit
		}
		return m, countdownCmd()
	case spinMsg:
		if c.failed != "" || c.handedOff {
			return m, nil
		}
		c.frame++
		return m, spinCmd()
	case tea.KeyPressMsg:
		key := msg.String()
		if c.failed != "" {
			switch key {
			case "enter", "r":
				if c.master {
					return m.startMaster(c.alias, c.socket)
				}
				return m.startConnect(c.alias)
			case "esc", "q":
				return m.leaveConnect()
			}
			return m, nil
		}
		if key == "esc" {
			if c.sess != nil {
				c.sess.Kill()
			}
			return m.leaveConnect()
		}
		if c.waiting {
			if key == "enter" {
				// Without the key: an agent may still have one the server takes.
				c.seq++
				return m.startSSH(false)
			}
			return m, nil
		}
		if p := c.prompt; p != nil && c.sess != nil {
			if p.Choice {
				switch key {
				case "y", "Y":
					c.sess.Answer("yes")
					c.prompt = nil
					c.steps[session.StepHostKey].attn = false
				case "n", "N":
					c.sess.Answer("no")
					c.prompt = nil
				}
				return m, nil
			}
			if key == "enter" {
				c.sess.Answer(c.input.Value())
				c.input.Reset() // the secret has no business staying in memory
				c.prompt = nil
				c.steps[p.Step].attn = false
				c.steps[p.Step].text = "checking"
				return m, nil
			}
			var cmd tea.Cmd
			c.input, cmd = c.input.Update(msg)
			return m, cmd
		}
		return m, nil
	}
	if c.prompt != nil {
		var cmd tea.Cmd
		c.input, cmd = c.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m Model) leaveConnect() (tea.Model, tea.Cmd) {
	m.conn = nil
	if m.exitAfter {
		return m, tea.Quit
	}
	m.mode = modeList
	return m, nil
}

// Summary is printed after the program exits when berth was started for a
// single connection, so the dead slosh pane says what it was.
func (m Model) Summary() string {
	if m.summary != "" {
		return m.summary
	}
	return ""
}

// Sign float size, and the pane size that leaves room for it.
const (
	signW, signH       = 36, 15
	signMinW, signMinH = 100, 26
)

// openSign floats the rotating warning sign in this pane's corner for a
// production session, when the pane is wide enough to spare the corner.
// Returns the float's pane id, or 0.
func (m Model) openSign(e *environment) int {
	var here slosh.Pane
	var ok bool
	if m.paneID != 0 {
		here, ok = m.slosh.PaneByID(m.paneID)
	} else {
		var err error
		here, err = m.slosh.Here()
		ok = err == nil
	}
	if !ok || here.ContentW < signMinW || here.ContentH < signMinH {
		return 0
	}
	cmd := fmt.Sprintf("%s sign --label %s --color %s --watch %d --self %%d", shq(berthExecutable()), shq(e.Label), shq(e.Hex), here.ID)
	id, err := m.slosh.OpenSign(here, cmd, signW, signH)
	if err != nil {
		return 0
	}
	return id
}

// envOf is the environment of a host by alias, nil when unknown.
func (m Model) envOf(alias string) *environment {
	if h := m.byAlias(alias); h != nil {
		return h.env()
	}
	return nil
}

// agentName says which agent will be asked to approve, from the host's
// effective IdentityAgent.
func (m Model) agentName(alias string) string {
	if h := m.byAlias(alias); h != nil && h.Eff != nil {
		agent := strings.ToLower(h.Eff.Get("identityagent"))
		switch {
		case strings.Contains(agent, "1password"):
			return "1Password"
		case strings.Contains(agent, "bitwarden"):
			return "Bitwarden"
		case strings.Contains(agent, "secretive"):
			return "Secretive"
		case strings.Contains(agent, "gnupg") || strings.Contains(agent, "gpg"):
			return "gpg-agent"
		}
	}
	return "your agent"
}

// berthExecutable is how spawned panes get the same connection screen.
func berthExecutable() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "berth"
}

// shq quotes s for a POSIX shell.
func shq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shqAll quotes each argument, with a trailing space when there are any.
func shqAll(args []string) string {
	var b strings.Builder
	for _, a := range args {
		b.WriteString(shq(a) + " ")
	}
	return b.String()
}

// spawnCommand is the shell line a slosh pane runs for alias: berth itself,
// so the pane gets the same connection screen and `r` reruns it, with the
// launching shell's PATH, ssh and agent socket carried over, since a pane
// slosh creates starts from a bare environment.
func spawnCommand(alias string) string { return spawnLine("connect", alias) }

// MasterCommand is the shell line for a pane that opens a control master
// for alias at berth's default socket, then closes.
func MasterCommand(alias string) string { return spawnLine("master", alias) }

func spawnLine(sub, alias string) string { return spawnPrefix() + sub + " " + shq(alias) }

// ConfirmCommand is the shell line for a pane that puts who's request to
// run command on alias to the person, and writes the answer to out.
func ConfirmCommand(who, alias, env, out, command string) string {
	return spawnPrefix() + "confirm " + shqAll([]string{"-who", who, "-alias", alias, "-env", env, "-out", out, "--", command})
}

// SecretCommand is the shell line for a pane that shows `berth secret`'s
// card with args.
func SecretCommand(args []string) string { return spawnPrefix() + "secret " + shqAll(args) }

// spawnPrefix is berth itself with the launching shell's environment, up
// to where the subcommand goes.
func spawnPrefix() string {
	env := []string{"env", "PATH=" + shq(os.Getenv("PATH")), "BERTH_SSH=" + shq(session.SSH)}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		env = append(env, "SSH_AUTH_SOCK="+shq(sock))
	}
	cfg := ""
	if session.ConfigFile != "" {
		cfg = "-config " + shq(session.ConfigFile) + " "
	}
	return strings.Join(env, " ") + " " + shq(berthExecutable()) + " " + cfg
}

type socketMsg struct {
	alias, path string
	up          bool
}

// keyStateMsg is one reading of the security key while sockets are open.
type keyStateMsg struct{ present bool }

func keyWatchCmd() tea.Cmd {
	return func() tea.Msg {
		time.Sleep(time.Second)
		return keyStateMsg{probe.TokenPresent()}
	}
}

// watchKey starts watching the security key while control sockets are
// open, so pulling the key closes every master too: a socket is an
// authenticated connection anyone on the machine can ride. Returns nil
// when there is nothing to watch, or a watch is already running.
func (m *Model) watchKey() tea.Cmd {
	if m.keyWatching || len(m.sockets) == 0 || !probe.TokenCheckable() {
		return nil
	}
	m.keyWatching = true
	return keyWatchCmd()
}

// onKeyState closes every socket the moment a key that was there is gone.
func (m Model) onKeyState(present bool) (Model, tea.Cmd) {
	if len(m.sockets) == 0 {
		m.keyWatching, m.keySeen = false, false
		return m, nil
	}
	if present {
		m.keySeen = true
		return m, keyWatchCmd()
	}
	if !m.keySeen {
		return m, keyWatchCmd() // never had the key: the sockets were opened without it
	}
	m.keySeen = false
	cmds := []tea.Cmd{keyWatchCmd()}
	for alias, path := range m.sockets {
		cmds = append(cmds, socketCloseCmd(alias, path))
	}
	cmds = append(cmds, m.say(fmt.Sprintf("%s: closing %d socket(s)", session.KeyRemoved, len(m.sockets)), true))
	return m, tea.Batch(cmds...)
}

type socketClosedMsg struct {
	alias string
	err   error
}

func socketCheckCmd(alias, path string) tea.Cmd {
	return func() tea.Msg { return socketMsg{alias, path, probe.SocketUp(alias, path)} }
}

func socketCloseCmd(alias, path string) tea.Cmd {
	return func() tea.Msg { return socketClosedMsg{alias, probe.SocketClose(alias, path)} }
}
