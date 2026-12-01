package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/axel-eck/berth/internal/probe"
	"github.com/axel-eck/berth/internal/session"
	"github.com/axel-eck/berth/internal/slosh"
	"github.com/axel-eck/berth/internal/sshconf"
	"github.com/axel-eck/berth/internal/ui"
)

// exitSSH is what berth's own failures exit with, as ssh does for its own:
// every lower code belongs to the remote command.
const exitSSH = 255

// masterWait bounds how long exec waits for somebody to authenticate in
// the pane it opened.
const masterWait = 5 * time.Minute

func findHost(cfg, alias string) (*sshconf.Block, error) {
	f, err := sshconf.Load(cfg)
	if err != nil {
		return nil, err
	}
	for _, b := range f.Hosts() {
		if a := b.Alias(); a != "" && a == alias {
			return b, nil
		}
	}
	return nil, fmt.Errorf("no host %q in %s (berth ls lists them)", alias, cfg)
}

// runLs is `berth ls`: the aliases, or with long one line per host with
// its environment, tags and whether a control master is up to ride.
func runLs(cfg string, long bool) int {
	f, err := sshconf.Load(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for _, b := range f.Hosts() {
		a := b.Alias()
		if a == "" {
			continue
		}
		if !long {
			fmt.Println(a)
			continue
		}
		env, tags, sock := ui.EnvName(b), strings.Join(b.Tags(), ","), "no-socket"
		if env == "" {
			env = "-"
		}
		if tags == "" {
			tags = "-"
		}
		if probe.RideArgs(a) != nil {
			sock = "socket-up"
		}
		fmt.Printf("%s\t%s\t%s\t%s\n", a, env, tags, sock)
	}
	return 0
}

// runExec is `berth exec ALIAS [--] COMMAND...`: one remote command over a
// control master, for callers with no terminal to authenticate on (scripts,
// agents). It never authenticates itself: without a live master it opens
// the connection screen in a slosh float for a person to answer, or fails.
func runExec(cfg string, args []string) int {
	if len(args) > 1 && args[1] == "--" {
		args = append(args[:1:1], args[2:]...)
	}
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: berth exec ALIAS [--] COMMAND...")
		return 2
	}
	alias, command := args[0], args[1:]
	b, err := findHost(cfg, alias)
	if err != nil {
		fmt.Fprintln(os.Stderr, "berth:", err)
		return exitSSH
	}
	ride := probe.RideArgs(alias)
	if ride == nil {
		if err := openMaster(alias); err != nil {
			fmt.Fprintln(os.Stderr, "berth:", err)
			return exitSSH
		}
		if ride = probe.RideArgs(alias); ride == nil {
			fmt.Fprintf(os.Stderr, "berth: %s: the control socket went away\n", alias)
			return exitSSH
		}
	}
	if env := ui.EnvName(b); env != "" {
		fmt.Fprintf(os.Stderr, "berth: %s · %s\n", strings.ToUpper(env), alias)
	}
	cmd := exec.Command(session.SSH, append(ride, command...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if ee := (&exec.ExitError{}); errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "berth:", err)
		return exitSSH
	}
	return 0
}

// openMaster floats `berth master alias` over the current slosh tab and
// waits for the socket: the touch, PIN or approval is the person's to give.
func openMaster(alias string) error {
	sl := slosh.Detect()
	if sl == nil {
		return fmt.Errorf("%s has no control socket open: run `berth master %s` in a terminal (or press M in berth), then try again", alias, alias)
	}
	pane, err := sl.OpenMaster(alias, ui.MasterCommand(alias))
	if err != nil {
		return fmt.Errorf("%s has no control socket open and the pane to open one failed: %w", alias, err)
	}
	fmt.Fprintf(os.Stderr, "berth: %s: waiting for you to authenticate in the floating pane\n", alias)
	path := probe.DefaultSocket(alias)
	deadline := time.Now().Add(masterWait)
	for tick := 0; time.Now().Before(deadline); tick++ {
		time.Sleep(250 * time.Millisecond)
		if probe.SocketUp(alias, path) {
			return nil
		}
		if tick%4 == 3 {
			if p, ok := sl.PaneByID(pane.ID); !ok || !p.Alive {
				if probe.SocketUp(alias, path) {
					return nil
				}
				return fmt.Errorf("%s: the connection was cancelled or failed, no control socket", alias)
			}
		}
	}
	sl.Close(pane.ID)
	return fmt.Errorf("%s: nobody authenticated within %s", alias, masterWait)
}

// startGuard leaves a detached `berth guard` behind a master opened by
// `berth master`, since no host list stays up to watch the key for it.
func startGuard(alias, path string) {
	if !probe.TokenCheckable() {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, append(session.Args(), "guard", alias, path)...)
	cmd.Env = append(os.Environ(), "BERTH_SSH="+session.SSH)
	// Its own session, so the pane closing does not take it along.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

// runGuard is `berth guard ALIAS SOCKET`: close the master the moment the
// security key is pulled. Like the host list's watch it only arms when the
// key was there to begin with, and it ends with the socket.
func runGuard(args []string, present func() bool) int {
	if len(args) != 2 {
		return 2
	}
	alias, path := args[0], args[1]
	if !present() {
		return 0
	}
	for {
		time.Sleep(time.Second)
		if _, err := os.Stat(path); err != nil {
			return 0
		}
		if !present() {
			probe.SocketClose(alias, path)
			return 0
		}
	}
}
