package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/axel-eck/berth/internal/hook"
	"github.com/axel-eck/berth/internal/slosh"
	"github.com/axel-eck/berth/internal/ui"
)

const (
	// confirmWait is how long a question stays up before it counts as a
	// no. Under the plugin's hook timeout, so the hook is the one to answer.
	confirmWait = 4 * time.Minute
	// confirmW, confirmH size the float for the card and a few lines of command.
	confirmW, confirmH = 80, 16
	// confirmShown caps the command handed to the card: it is one argument
	// of a shell line, and the card shows a few lines of it at most.
	confirmShown = 600
)

// promptInFloat is the hook's Prompter inside slosh: the question goes on
// a card floated in the middle of the tab the person is looking at.
func promptInFloat(v hook.Verdict, command string) hook.Answer {
	sl := slosh.Detect()
	if sl == nil {
		return hook.Unavailable
	}
	dir, err := os.MkdirTemp("", "berth-confirm-*")
	if err != nil {
		return hook.Unavailable
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "answer")
	command = strings.Join(strings.Fields(command), " ")
	if r := []rune(command); len(r) > confirmShown {
		command = string(r[:confirmShown]) + "…"
	}
	name := "berth"
	if v.Alias != "" {
		name = strings.ToUpper(v.Env) + " · " + v.Alias
	}
	pane, err := sl.OpenDialog(name, ui.ConfirmCommand("Claude", v.Alias, v.Env, out, command), confirmW, confirmH)
	if err != nil {
		return hook.Unavailable
	}
	defer sl.Close(pane.ID)
	read := func() (hook.Answer, bool) {
		b, err := os.ReadFile(out)
		if err != nil {
			return hook.No, false
		}
		if strings.TrimSpace(string(b)) == "yes" {
			return hook.Yes, true
		}
		return hook.No, true
	}
	deadline := time.Now().Add(confirmWait)
	for tick := 0; time.Now().Before(deadline); tick++ {
		time.Sleep(100 * time.Millisecond)
		if a, ok := read(); ok {
			return a
		}
		if tick%10 == 9 {
			if p, ok := sl.PaneByID(pane.ID); !ok || !p.Alive {
				a, _ := read()
				return a // closed without an answer is a no
			}
		}
	}
	return hook.No
}

// runConfirm is `berth confirm`: the card itself, in the pane the hook
// opened. The answer goes to -out, written whole or not at all.
func runConfirm(args []string) int {
	fs := flag.NewFlagSet("confirm", flag.ContinueOnError)
	who := fs.String("who", "An agent", "who is asking")
	alias := fs.String("alias", "", "the host, empty when it cannot be told")
	env := fs.String("env", "", "the host's environment")
	out := fs.String("out", "", "file the answer is written to")
	if err := fs.Parse(args); err != nil || *out == "" {
		return 2
	}
	pal := ui.DefaultPalette(true)
	if sl := slosh.Detect(); sl != nil {
		if name, theme, err := sl.Theme(); err == nil {
			pal = ui.PaletteFromSlosh(name, theme)
		}
	}
	answer := "no"
	final, err := tea.NewProgram(ui.NewConfirm(pal, *who, *alias, *env, strings.Join(fs.Args(), " "))).Run()
	if c, ok := final.(ui.Confirm); err == nil && ok && c.Allowed() {
		answer = "yes"
	}
	tmp := *out + ".tmp"
	if os.WriteFile(tmp, []byte(answer+"\n"), 0o600) != nil || os.Rename(tmp, *out) != nil {
		return 1
	}
	return 0
}
