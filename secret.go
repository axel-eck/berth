package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/axel-eck/berth/internal/probe"
	"github.com/axel-eck/berth/internal/session"
	"github.com/axel-eck/berth/internal/slosh"
	"github.com/axel-eck/berth/internal/ui"
)

const (
	// secretWait is how long the card stays up before it counts as declined.
	secretWait = 5 * time.Minute
	// secretW, secretH size the float for the card.
	secretW, secretH = 80, 18
)

const secretUsage = `usage: berth secret [-key NAME | -append] [-sudo] [-n] [-note TEXT] ALIAS PATH

Asks the person for a value on a card and writes it to PATH on the host.
The caller never sees it: it goes from the card to the host over the
control master.

  (default)    the value becomes the file's whole content
  -key NAME    set the line NAME=value in the file, replacing it if present
  -append      add the value as a new last line
  -sudo        write as root (sudo -n)
  -n           no trailing newline (whole-file mode)
  -note TEXT   shown on the card: what the value is, where to find it
`

// secretReq is one request to put a secret on a host.
type secretReq struct {
	alias, path, key, note string
	appendTo, sudo, bare   bool
}

var secretKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// The scripts read the value on stdin; $1 is the file, $2 the key. A new
// file is private to its owner, an existing one keeps its mode and inode.
const (
	secretWrite  = `umask 077; cat > "$1"`
	secretAppend = `umask 077; cat >> "$1"`
	secretSetKey = `umask 077
v=$(cat) || exit 1
[ -e "$1" ] || : > "$1" || exit 1
t=$(mktemp) || exit 1
K="$2" V="$v" awk 'BEGIN { k = ENVIRON["K"]; v = ENVIRON["V"] }
index($0, k "=") == 1 { if (!d) { print k "=" v; d = 1 }; next }
{ print }
END { if (!d) print k "=" v }' "$1" > "$t" && cat "$t" > "$1"
s=$?; rm -f "$t"; exit $s`
)

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// script is what runs on the host, and data what it is fed for value.
func (r secretReq) script() string {
	switch {
	case r.key != "":
		return secretSetKey
	case r.appendTo:
		return secretAppend
	}
	return secretWrite
}

func (r secretReq) data(value string) string {
	if r.key != "" || r.bare {
		return value
	}
	return value + "\n"
}

// remote is the command line handed to ssh. The script is a constant and
// the path and key are its arguments, so nothing the asker chose is parsed
// as shell. A leading ~/ is the login user's home, with sudo too.
func (r secretReq) remote() string {
	target := shq(r.path)
	if rest, ok := strings.CutPrefix(r.path, "~/"); ok {
		target = `"$HOME"/` + shq(rest)
	}
	cmd := "sh -c " + shq(r.script()) + " berth " + target
	if r.key != "" {
		cmd += " " + shq(r.key)
	}
	if r.sudo {
		cmd = "sudo -n " + cmd
	}
	return cmd
}

// how is the card's line about what happens to the file.
func (r secretReq) how() string {
	h := "becomes the file's whole content"
	switch {
	case r.key != "":
		h = "sets the line " + r.key + "=… in that file"
	case r.appendTo:
		h = "added as a new last line of that file"
	}
	if r.sudo {
		h += ", as root"
	}
	return h
}

func (r secretReq) where() string {
	w := r.alias + ":" + r.path
	if r.key != "" {
		w += " (" + r.key + ")"
	}
	return w
}

// args are the flags that rebuild r in the pane that shows the card.
func (r secretReq) args() []string {
	var a []string
	if r.key != "" {
		a = append(a, "-key", r.key)
	}
	if r.appendTo {
		a = append(a, "-append")
	}
	if r.sudo {
		a = append(a, "-sudo")
	}
	if r.bare {
		a = append(a, "-n")
	}
	if r.note != "" {
		a = append(a, "-note", r.note)
	}
	return append(a, "--", r.alias, r.path)
}

// runSecret is `berth secret`: a value the person types on berth's card
// lands in a file on the host without passing through the caller. With a
// terminal the card is drawn right there; without one (an agent) it floats
// in the slosh tab the person is looking at.
func runSecret(cfg string, args []string) int {
	fs := flag.NewFlagSet("secret", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, secretUsage) }
	var r secretReq
	fs.StringVar(&r.key, "key", "", "")
	fs.BoolVar(&r.appendTo, "append", false, "")
	fs.BoolVar(&r.sudo, "sudo", false, "")
	fs.BoolVar(&r.bare, "n", false, "")
	fs.StringVar(&r.note, "note", "", "")
	who := fs.String("who", "", "")
	out := fs.String("out", "", "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 2 || fs.Arg(0) == "" || fs.Arg(1) == "" || strings.HasSuffix(fs.Arg(1), "/") {
		fs.Usage()
		return 2
	}
	r.alias, r.path = fs.Arg(0), fs.Arg(1)
	switch {
	case r.key != "" && (r.appendTo || r.bare):
		fmt.Fprintln(os.Stderr, "berth: -key goes with neither -append nor -n")
		return 2
	case r.key != "" && !secretKeyRe.MatchString(r.key):
		fmt.Fprintf(os.Stderr, "berth: %q is not a key name\n", r.key)
		return 2
	}
	b, err := findHost(cfg, r.alias)
	if err != nil {
		fmt.Fprintln(os.Stderr, "berth:", err)
		return exitSSH
	}
	env := ui.EnvName(b)

	if *out != "" { // the pane the caller opened
		res := askAndSend(r, env, *who)
		if sl := slosh.Detect(); sl != nil && res != "cancelled" {
			if res == "ok" {
				sl.Notify("secret written to " + r.where())
			} else {
				sl.Notify("secret not written to " + r.where())
			}
		}
		tmp := *out + ".tmp"
		if os.WriteFile(tmp, []byte(res+"\n"), 0o600) != nil || os.Rename(tmp, *out) != nil {
			return 1
		}
		return 0
	}

	if probe.RideArgs(r.alias) == nil {
		if err := openMaster(r.alias); err != nil {
			fmt.Fprintln(os.Stderr, "berth:", err)
			return exitSSH
		}
	}
	var res string
	if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) {
		res = askAndSend(r, env, "")
	} else if res, err = askInFloat(r, env); err != nil {
		fmt.Fprintln(os.Stderr, "berth:", err)
		return exitSSH
	}
	switch {
	case res == "ok":
		fmt.Println("berth: secret written to " + r.where())
		return 0
	case res == "cancelled":
		fmt.Fprintf(os.Stderr, "berth: the user was asked for the secret for %s and declined. Do not ask again or get the value another way: ask them how they want to proceed.\n", r.where())
		return 1
	}
	fmt.Fprintf(os.Stderr, "berth: %s: %s\n", r.where(), strings.TrimPrefix(res, "error: "))
	return exitSSH
}

// askAndSend shows the card on this terminal and sends what was entered.
// It answers "ok", "cancelled" or "error: why", never the value.
func askAndSend(r secretReq, env, who string) string {
	pal := ui.DefaultPalette(true)
	if sl := slosh.Detect(); sl != nil {
		if name, theme, err := sl.Theme(); err == nil {
			pal = ui.PaletteFromSlosh(name, theme)
		}
	}
	final, err := tea.NewProgram(ui.NewSecret(pal, who, r.alias, env, r.path, r.how(), r.note, r.key != "")).Run()
	if err != nil {
		return "error: " + err.Error()
	}
	card, _ := final.(ui.Secret)
	value, sent := card.Value()
	if !sent {
		return "cancelled"
	}
	if err := sendSecret(r, value); err != nil {
		return "error: " + err.Error()
	}
	return "ok"
}

// sendSecret feeds value to the host's script over the control master.
func sendSecret(r secretReq, value string) error {
	ride := probe.RideArgs(r.alias)
	if ride == nil {
		return errors.New("the control socket went away")
	}
	cmd := exec.Command(session.SSH, append(ride, r.remote())...)
	cmd.Stdin = strings.NewReader(r.data(value))
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Run(); err != nil {
		// The script echoes nothing it read, so this is sh, sudo or ssh.
		if msg := strings.Join(strings.Fields(said.String()), " "); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

// askInFloat puts the card in a float of the tab the person is looking at
// and waits for that pane to say how it went.
func askInFloat(r secretReq, env string) (string, error) {
	sl := slosh.Detect()
	if sl == nil {
		return "", fmt.Errorf("there is no terminal here to ask for the secret on: the user has to run `berth secret %s` in one themselves", strings.Join(r.args(), " "))
	}
	dir, err := os.MkdirTemp("", "berth-secret-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "result")
	who := "An agent"
	if os.Getenv("CLAUDECODE") != "" {
		who = "Claude"
	}
	pane, err := sl.OpenDialog("secret · "+r.alias, ui.SecretCommand(append([]string{"-who", who, "-out", out}, r.args()...)), secretW, secretH)
	if err != nil {
		return "", fmt.Errorf("the pane to ask for the secret in failed: %w", err)
	}
	defer sl.Close(pane.ID)
	fmt.Fprintf(os.Stderr, "berth: %s: waiting for you to enter the secret in the floating pane\n", r.alias)
	read := func() (string, bool) {
		b, err := os.ReadFile(out)
		return strings.TrimSpace(string(b)), err == nil
	}
	deadline := time.Now().Add(secretWait)
	for tick := 0; time.Now().Before(deadline); tick++ {
		time.Sleep(100 * time.Millisecond)
		if res, ok := read(); ok {
			return res, nil
		}
		if tick%10 == 9 {
			if p, ok := sl.PaneByID(pane.ID); !ok || !p.Alive {
				if res, ok := read(); ok {
					return res, nil
				}
				return "cancelled", nil // closed without an answer
			}
		}
	}
	return "cancelled", nil
}
