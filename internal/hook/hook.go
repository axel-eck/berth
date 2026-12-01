// Package hook is berth's side of a Claude Code PreToolUse hook: it reads
// the Bash call the agent is about to make and keeps ssh behind berth.
// Direct ssh, scp, sftp and rsync-over-ssh are denied with a pointer to
// `berth exec`; a `berth exec` on a production host is put to the user.
//
// It reads a command line, it does not run a shell: ssh reached through a
// script, a Makefile or a variable is not seen. A guard rail for an agent
// that means well, not a sandbox.
package hook

import (
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/axel-eck/berth/internal/sshconf"
	"github.com/axel-eck/berth/internal/ui"
)

// Verdict is what the hook answers; the zero value lets the call through
// to Claude Code's ordinary permission flow.
type Verdict struct {
	Decision string // "", "ask" or "deny"
	Reason   string
	// For an ask: the host in question and its environment. Both empty
	// when the host cannot be read off the line.
	Alias, Env string
}

// Answer is what the person said to an ask.
type Answer int

const (
	Unavailable Answer = iota // there was nowhere to put the question
	Yes
	No
)

// Prompter puts an ask to the person on berth's own screen. command is
// the whole line the agent wants to run.
type Prompter func(v Verdict, command string) Answer

const (
	ask  = "ask"
	deny = "deny"
)

const denySSH = "Direct ssh is off here: every remote command goes through berth. " +
	"Run `berth exec <alias> -- <command>` (`berth ls -l` lists aliases with their environment). " +
	"For files, `rsync -e 'berth exec' <src> <alias>:<dst>`, or pipe through `berth exec <alias> -- 'cat > <path>'`."

// Run answers one PreToolUse call read from in. cfg is the ssh config that
// names the hosts. An ask goes to prompt first; only when that has nowhere
// to show it (nil, or Unavailable) is it left to Claude Code's own prompt.
// Always 0: a hook that fails must not block the session.
func Run(in io.Reader, out io.Writer, cfg string, prompt Prompter) int {
	var call struct {
		ToolName  string `json:"tool_name"`
		ToolInput struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if json.NewDecoder(in).Decode(&call) != nil || call.ToolName != "Bash" {
		return 0
	}
	v := Check(call.ToolInput.Command, configEnvs(cfg))
	if v.Decision == ask && prompt != nil {
		switch prompt(v, call.ToolInput.Command) {
		case Yes:
			return 0
		case No:
			v = Verdict{Decision: deny, Reason: refused(v.Alias)}
		}
	}
	if v.Decision == "" {
		return 0
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false) // the reason is read by a model, not a browser
	enc.Encode(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       v.Decision,
		"permissionDecisionReason": v.Reason,
	}})
	return 0
}

func refused(alias string) string {
	host := "this host"
	if alias != "" {
		host = alias
	}
	return "The user was asked in berth and refused this command on " + host + ". " +
		"Do not retry it or reach the host another way: ask them what they want instead."
}

// EnvOf names the environment of a host alias in the given config file
// ("" for the default one); known is false when no stanza has that alias.
type EnvOf func(cfg, alias string) (env string, known bool)

func configEnvs(defaultCfg string) EnvOf {
	loaded := map[string]map[string]string{}
	return func(cfg, alias string) (string, bool) {
		if cfg == "" {
			cfg = defaultCfg
		}
		envs, ok := loaded[cfg]
		if !ok {
			envs = map[string]string{}
			if f, err := sshconf.Load(cfg); err == nil {
				for _, b := range f.Hosts() {
					if a := b.Alias(); a != "" {
						envs[a] = ui.EnvName(b)
					}
				}
			}
			loaded[cfg] = envs
		}
		env, known := envs[alias]
		return env, known
	}
}

// Check reads one shell line. The strictest finding wins: deny over ask.
func Check(line string, envOf EnvOf) Verdict {
	var v Verdict
	for _, words := range split(dropHeredocs(line)) {
		got := checkCommand(words, envOf)
		if got.Decision == deny {
			return got
		}
		if got.Decision == ask && v.Decision == "" {
			v = got
		}
	}
	return v
}

var (
	assignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	countRe  = regexp.MustCompile(`^[0-9.]+[smhd]?$`)
	// remoteRe is rsync's host:path, with or without a user.
	remoteRe = regexp.MustCompile(`^(?:[^/:@\s]+@)?([^/:@\s]+):`)
	// A host berth cannot read off the line: a variable, a substitution, a glob.
	dynamicRe = regexp.MustCompile("[$`*?{}]")
)

var (
	keywords = map[string]bool{"if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true, "!": true, "{": true}
	wrappers = map[string]bool{"sudo": true, "doas": true, "env": true, "command": true, "exec": true, "nohup": true, "nice": true, "time": true, "timeout": true, "xargs": true, "caffeinate": true, "stdbuf": true}
	shells   = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true}
	sshLike  = map[string]bool{"ssh": true, "scp": true, "sftp": true, "autossh": true, "mosh": true, "sshpass": true, "ssh-copy-id": true, "slogin": true}
)

func checkCommand(words []string, envOf EnvOf) Verdict {
	// What runs is the first word that is not an assignment, a keyword or a
	// wrapper with its options.
	wrapped := false
	for len(words) > 0 {
		w := words[0]
		switch {
		case assignRe.MatchString(w), keywords[w]:
		case wrapped && (strings.HasPrefix(w, "-") || countRe.MatchString(w)):
		case wrappers[filepath.Base(w)]:
			wrapped = true
		default:
			return checkNamed(filepath.Base(w), words[1:], envOf)
		}
		words = words[1:]
	}
	return Verdict{}
}

func checkNamed(name string, args []string, envOf EnvOf) Verdict {
	switch {
	case sshLike[name]:
		if name == "ssh" && len(args) > 0 && (args[0] == "-V" || args[0] == "-G" || args[0] == "-Q") {
			return Verdict{} // asks ssh about itself or the config: no connection
		}
		return Verdict{Decision: deny, Reason: denySSH}
	case name == "rsync":
		return checkRsync(args, envOf)
	case name == "berth":
		return checkBerth(args, envOf)
	case name == "eval":
		return Check(strings.Join(args, " "), envOf)
	case shells[name]:
		for i, a := range args {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "c") && i+1 < len(args) {
				return Check(args[i+1], envOf)
			}
		}
	}
	return Verdict{}
}

// berthExec picks the config and alias out of `[-config FILE] exec ALIAS`;
// ok is false when the words are not a berth exec at all.
func berthExec(args []string) (cfg, alias string, ok bool) {
	for len(args) > 0 {
		a := strings.TrimPrefix(args[0], "-")
		switch {
		case a == "config" || a == "-config":
			if len(args) < 2 {
				return "", "", false
			}
			cfg, args = args[1], args[2:]
		case strings.HasPrefix(a, "config=") || strings.HasPrefix(a, "-config="):
			_, cfg, _ = strings.Cut(a, "=")
			args = args[1:]
		case args[0] == "exec":
			if len(args) > 1 && args[1] != "--" {
				alias = args[1]
			}
			return cfg, alias, true
		default:
			return "", "", false
		}
	}
	return "", "", false
}

func checkBerth(args []string, envOf EnvOf) Verdict {
	cfg, alias, ok := berthExec(args)
	if !ok {
		return Verdict{}
	}
	return checkHost(cfg, alias, envOf)
}

// checkHost puts a production host, or one that cannot be read off the
// line, to the user. An alias no stanza has is berth's to refuse.
func checkHost(cfg, alias string, envOf EnvOf) Verdict {
	if alias == "" || dynamicRe.MatchString(alias) || dynamicRe.MatchString(cfg) {
		return Verdict{Decision: ask, Reason: "berth cannot tell from this command which host it runs on, so it may be production"}
	}
	if env, _ := envOf(cfg, alias); env == "prod" {
		return Verdict{Decision: ask, Reason: "PROD · " + alias + ": this runs on a production host", Alias: alias, Env: env}
	}
	return Verdict{}
}

func checkRsync(args []string, envOf EnvOf) Verdict {
	rsh, hosts := "", []string(nil)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--rsh" && i+1 < len(args):
			i++
			rsh = args[i]
		case strings.HasPrefix(a, "--rsh="):
			rsh = strings.TrimPrefix(a, "--rsh=")
		case strings.HasPrefix(a, "--"):
		case strings.HasPrefix(a, "-"):
			// -e, alone or closing a cluster of short options (-ave).
			if strings.HasSuffix(a, "e") && i+1 < len(args) {
				i++
				rsh = args[i]
			}
		default:
			if m := remoteRe.FindStringSubmatch(a); m != nil {
				hosts = append(hosts, m[1])
			}
		}
	}
	if len(hosts) == 0 {
		return Verdict{} // local copy
	}
	shell := strings.Fields(rsh)
	if len(shell) == 0 || filepath.Base(shell[0]) != "berth" {
		return Verdict{Decision: deny, Reason: denySSH}
	}
	cfg, _, ok := berthExec(shell[1:])
	if !ok {
		return Verdict{Decision: deny, Reason: denySSH}
	}
	for _, h := range hosts {
		if v := checkHost(cfg, h, envOf); v.Decision != "" {
			return v
		}
	}
	return Verdict{}
}

var heredocRe = regexp.MustCompile(`<<-?\s*["']?([A-Za-z_][A-Za-z0-9_]*)["']?`)

// dropHeredocs removes here-document bodies: they are data for the command
// (or a script for the remote side), not commands this shell runs.
func dropHeredocs(line string) string {
	var out []string
	end := ""
	for _, l := range strings.Split(line, "\n") {
		if end != "" {
			if strings.TrimSpace(l) == end {
				end = ""
			}
			continue
		}
		if m := heredocRe.FindStringSubmatch(l); m != nil {
			end = m[1]
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// split cuts a shell line into simple commands, each a list of words with
// the quotes removed. Command and process substitutions are commands of
// their own, wherever they sit.
func split(line string) [][]string {
	var (
		cmds   [][]string
		words  []string
		word   strings.Builder
		inWord bool
		single bool
		double bool
		outer  []bool // the double-quote state around each open substitution
	)
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	endCmd := func() {
		endWord()
		if len(words) > 0 {
			cmds = append(cmds, words)
			words = nil
		}
	}
	open := func() {
		endCmd()
		outer = append(outer, double)
		double = false
	}
	shut := func() {
		endCmd()
		double = outer[len(outer)-1]
		outer = outer[:len(outer)-1]
	}
	r := []rune(line)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case single:
			if c == '\'' {
				single = false
			} else {
				word.WriteRune(c)
			}
		case c == '\\' && i+1 < len(r):
			i++
			if r[i] != '\n' {
				word.WriteRune(r[i])
				inWord = true
			}
		case c == '$' && i+1 < len(r) && r[i+1] == '(':
			i++
			open()
		case c == '`':
			if len(outer) > 0 && !double {
				shut()
			} else {
				open()
			}
		case double:
			if c == '"' {
				double = false
			} else {
				word.WriteRune(c)
			}
		case c == '"':
			double, inWord = true, true
		case c == '\'':
			single, inWord = true, true
		case c == ')' && len(outer) > 0:
			shut()
		case c == ';' || c == '|' || c == '&' || c == '\n' || c == '(' || c == ')':
			endCmd()
		case c == ' ' || c == '\t':
			endWord()
		case c == '#' && !inWord:
			for i < len(r) && r[i] != '\n' {
				i++
			}
			endCmd()
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	endCmd()
	return cmds
}
