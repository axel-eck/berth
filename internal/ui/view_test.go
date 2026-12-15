package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/axel-eck/berth/internal/probe"
	"github.com/axel-eck/berth/internal/session"
)

const fixture = `Host *
	IdentityAgent "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"

# proxmox box
Host pve
	# tags: homelab
	HostName 10.0.0.100
	User root
	SetEnv TERM=xterm-256color

Host omni
	HostName 203.0.113.23
	User ubuntu
`

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "right":
			msg = tea.KeyPressMsg{Code: tea.KeyRight}
		default:
			r := []rune(k)[0]
			msg = tea.KeyPressMsg{Code: r, Text: k}
		}
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

func load(t *testing.T, w, h int) Model {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BERTH_SPLASH", "0")
	m := New(path, nil, DefaultPalette(true), true)
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = next.(Model)
	next, _ = m.Update(loadCmd(path)())
	return next.(Model)
}

func lines(m Model) []string { return strings.Split(m.View().Content, "\n") }

func assertGrid(t *testing.T, name string, m Model) {
	t.Helper()
	ls := lines(m)
	if len(ls) != m.height {
		t.Errorf("%s: %d lines for height %d", name, len(ls), m.height)
	}
	for i, l := range ls {
		if w := lipgloss.Width(l); w != m.width {
			t.Errorf("%s: line %d is %d wide, want %d: %q", name, i, w, m.width, ansi.Strip(l))
		}
	}
}

func TestListRendersEveryHost(t *testing.T) {
	m := load(t, 120, 30)
	plain := ansi.Strip(m.View().Content)
	for _, want := range []string{"pve", "root@10.0.0.100", "#homelab", "omni", "defaults", "proxmox box", "override"} {
		if !strings.Contains(plain, want) {
			t.Errorf("list view lacks %q:\n%s", want, plain)
		}
	}
	assertGrid(t, "list", m)
}

func TestFormHelpAndConfirmStayOnGrid(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 24}, {60, 16}} {
		m := load(t, size[0], size[1])
		assertGrid(t, "list", m)
		assertGrid(t, "help", press(m, "?"))
		assertGrid(t, "confirm", press(m, "d"))
		f := press(m, "e")
		if f.mode != modeForm || f.form == nil || f.form.fields[fAlias].value() != "pve" {
			t.Fatalf("e should open the form on pve")
		}
		if f.form.fields[fAuth].value() != authInherit || f.form.fields[fTerm].value() != "xterm-256color" {
			t.Errorf("form did not read the stanza back: auth=%s term=%s", f.form.fields[fAuth].value(), f.form.fields[fTerm].value())
		}
		assertGrid(t, "form", f)
		assertGrid(t, "form-select", press(f, "tab", "tab", "tab", "tab", "tab", "right"))
	}
}

func TestConnectCardStaysOnGrid(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 24}, {50, 14}} {
		m := load(t, size[0], size[1])
		m.conn = newConnect("pve", m.pal)
		m.mode = modeConnect
		for _, ev := range []session.Event{
			{Kind: session.EvStep, Step: session.StepConnect, Text: "connected", Done: true},
			{Kind: session.EvStep, Step: session.StepHostKey, Text: "host key ED25519", Detail: "SHA256:nWMyJVx9zEGElfFCrw0HokzZHZdOr0r53qCKwxZSDb8"},
			{Kind: session.EvPrompt, Step: session.StepHostKey, Text: "trust this host key?", Choice: true, Context: []string{"The authenticity of host '10.0.0.100' can't be established.", "ED25519 key fingerprint is: SHA256:nWMyJVx9zEGElfFCrw0HokzZHZdOr0r53qCKwxZSDb8"}},
			{Kind: session.EvNote, Text: "no post-quantum key exchange: the server should be upgraded", Warn: true},
		} {
			m.conn.apply(ev)
		}
		assertGrid(t, "connect-hostkey", m)
		// A short terminal cuts the card; only check content where it fits.
		tall := size[1] >= 24
		plain := ansi.Strip(m.View().Content)
		for _, want := range []string{"root@10.0.0.100", "✓ connected", "trust and continue", "post-quantum"} {
			if tall && !strings.Contains(plain, want) {
				t.Errorf("%v: connect card lacks %q", size, want)
			}
		}
		m.conn.apply(session.Event{Kind: session.EvPrompt, Step: session.StepAuth, Text: "PIN", Detail: "ED25519-SK id_ed25519_sk", Secret: true})
		m.conn.apply(session.Event{Kind: session.EvStep, Step: session.StepAuth, Text: "touch your YubiKey", Attn: true})
		assertGrid(t, "connect-pin", m)
		m.conn.apply(session.Event{Kind: session.EvExit, Err: errors.New("Permission denied (publickey)")})
		assertGrid(t, "connect-failed", m)
		if tall && !strings.Contains(ansi.Strip(m.View().Content), "Permission denied") {
			t.Errorf("%v: failure not shown", size)
		}
	}
}

func TestSpawnCommandCarriesEnvironment(t *testing.T) {
	t.Setenv("PATH", "/opt/homebrew/bin:/usr/bin")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/it's a sock")
	old := session.SSH
	session.SSH = "/opt/homebrew/bin/ssh"
	t.Cleanup(func() { session.SSH = old })
	got := spawnCommand("pve")
	for _, want := range []string{"env PATH='/opt/homebrew/bin:/usr/bin'", "BERTH_SSH='/opt/homebrew/bin/ssh'", `SSH_AUTH_SOCK='/tmp/it'\''s a sock'`, "' connect 'pve'"} {
		if !strings.Contains(got, want) {
			t.Errorf("spawn command lacks %q:\n%s", want, got)
		}
	}
}

func TestFormRejectsValuesSshWouldChokeOn(t *testing.T) {
	m := press(load(t, 100, 24), "a")
	m = press(m, strings.Split("box", "")...)
	m = press(m, "tab", "tab", "tab", "tab", "tab", "tab") // to key file
	m = press(m, strings.Split("~/my key", "")...)
	if err := m.form.validate(m.hosts); err == nil {
		t.Fatal("a key file with a space must be refused: ssh fails on every host afterwards")
	}
}

func TestSplashRendersOnGrid(t *testing.T) {
	m := load(t, 100, 24)
	for motion := 0; motion < motionCount; motion++ {
		for fx := 0; fx < fxCount; fx++ {
			m.splash = &splash{motion: motion, fx: fx, seed: 42}
			m.mode = modeSplash
			for _, tt := range []float64{0, 0.3, 0.8, 1.1} {
				out := strings.Split(m.renderSplash(tt), "\n")
				if len(out) != m.height {
					t.Fatalf("motion %d fx %d t=%.1f: %d lines", motion, fx, tt, len(out))
				}
				for i, l := range out {
					if w := lipgloss.Width(l); w != m.width {
						t.Fatalf("motion %d fx %d t=%.1f: line %d is %d wide", motion, fx, tt, i, w)
					}
				}
			}
		}
	}
}

func TestEnvironmentFromTagsAndComment(t *testing.T) {
	m := load(t, 100, 24)
	pve := m.byAlias("pve")
	if pve.env() != nil {
		t.Fatalf("homelab is not an environment")
	}
	pve.Block.SetTags([]string{"production", "homelab"})
	pve.Tags = pve.Block.Tags()
	if e := pve.env(); e == nil || e.Name != "prod" {
		t.Fatalf("a production tag should mean prod, got %v", e)
	}
	setEnvComment(pve.Block, "staging")
	if e := pve.env(); e == nil || e.Name != "staging" {
		t.Fatalf("an explicit # env: wins over tags, got %v", e)
	}
	if !strings.Contains(pve.Block.File.Content(), "\t# env: staging\n") {
		t.Fatalf("env comment not written:\n%s", pve.Block.File.Content())
	}
	setEnvComment(pve.Block, "")
	if strings.Contains(pve.Block.File.Content(), "env:") {
		t.Fatal("env comment not removed")
	}
	m.refilter()
	assertGrid(t, "list-with-env", m)
	m.conn = newConnect("pve", m.pal)
	m.mode = modeConnect
	assertGrid(t, "card-with-env", m)
	if !strings.Contains(ansi.Strip(m.View().Content), "PROD · pve") {
		t.Fatal("the connection card should carry the environment in its title")
	}
}

func TestSocketPromptAndMasterCard(t *testing.T) {
	m := load(t, 100, 24)
	m = press(m, "M")
	if m.mode != modeSocket || m.socketInput.Value() != "/tmp/ssh-pve" {
		t.Fatalf("M should ask for a socket path prefilled with berth's default, got %q", m.socketInput.Value())
	}
	assertGrid(t, "socket-prompt", m)
	m = press(m, "esc")
	if m.mode != modeList {
		t.Fatal("esc should leave the socket prompt")
	}
	m.conn = newMaster("pve", "/tmp/ssh-pve", m.pal)
	m.mode = modeConnect
	m.conn.apply(session.Event{Kind: session.EvStep, Step: session.StepSession, Text: "master in the background", Done: true})
	assertGrid(t, "master-card", m)
	if !strings.Contains(ansi.Strip(m.View().Content), "control master") {
		t.Fatal("the card should say it is opening a control master")
	}
	// ssh exiting 0 is the success of a master: the socket is recorded.
	next, _ := m.updateConnect(sessionEventMsg{session.Event{Kind: session.EvExit, Code: 0}})
	m = next.(Model)
	if m.mode != modeList || m.sockets["pve"] != "/tmp/ssh-pve" {
		t.Fatalf("a master exiting 0 should record the socket, got mode %d sockets %v", m.mode, m.sockets)
	}
	assertGrid(t, "list-with-socket", m)
	if !strings.Contains(ansi.Strip(m.View().Content), "⌁") {
		t.Fatal("the list should mark a host with a live socket")
	}
}

func TestFilterNarrowsAndEscClears(t *testing.T) {
	m := press(load(t, 100, 24), "/", "o", "m", "n")
	if m.current() == nil || m.current().Alias != "omni" {
		t.Fatalf("filter 'omn' should land on omni")
	}
	m = press(m, "esc")
	if m.filter.Value() != "" {
		t.Fatalf("esc should clear the filter")
	}
	m = press(m, "/", "#", "h", "o", "m", "e")
	if m.current() == nil || m.current().Alias != "pve" {
		t.Fatalf("filter '#home' should find the tagged host")
	}
}

func TestGroupingByTag(t *testing.T) {
	m := load(t, 100, 24)
	if !m.grouped {
		t.Fatal("a tagged host should turn grouping on")
	}
	var kinds []string
	for _, it := range m.items {
		if it.kind == itemHeader {
			kinds = append(kinds, "#"+it.group)
		} else {
			kinds = append(kinds, m.hosts[it.host].Alias)
		}
	}
	want := "#homelab pve #untagged omni #defaults *"
	if got := strings.Join(kinds, " "); got != want {
		t.Fatalf("grouped rows:\n got %s\nwant %s", got, want)
	}
	assertGrid(t, "grouped", m)
	m = press(m, "g", "space") // fold #homelab
	if len(m.items) != 5 || m.items[1].kind != itemHeader {
		t.Fatalf("space on a header should fold it: %d rows", len(m.items))
	}
	m = press(m, "#")
	if m.grouped || len(m.items) != 3 {
		t.Fatalf("# should turn grouping off: grouped=%v rows=%d", m.grouped, len(m.items))
	}
}

func TestAddHostWritesStanza(t *testing.T) {
	m := load(t, 100, 24)
	m = press(m, "a")
	for i, v := range []string{"bastion", "10.9.9.9", "ops", "2200"} {
		if i > 0 {
			m = press(m, "tab")
		}
		m = press(m, strings.Split(v, "")...)
	}
	m = press(m, "tab", "tab", "right") // jump (blank), auth -> 1Password
	if err := m.form.validate(m.hosts); err != nil {
		t.Fatal(err)
	}
	m.form.apply(m.file)
	got := m.file.Content()
	// The socket path depends on the OS and on 1Password being installed.
	want := "\nHost bastion\n\tHostName 10.9.9.9\n\tUser ops\n\tPort 2200\n\tIdentityAgent \"" + onePasswordSocket() + "\"\n"
	if !strings.HasSuffix(got, want) {
		t.Fatalf("stanza written:\n%s", got)
	}
}

func TestSecurityKeyNamesAreTheSKFilesOnDisk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"id_ed25519_sk", "id_ed25519"} {
		if err := os.WriteFile(filepath.Join(home, ".ssh", f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := &Host{Alias: "pve", Eff: probe.Effective{"identityfile": {"~/.ssh/id_ed25519", "~/.ssh/id_ecdsa_sk", "~/.ssh/id_ed25519_sk"}}}
	if got := h.securityKeyNames(); len(got) != 1 || got[0] != "id_ed25519_sk" {
		t.Errorf("securityKeyNames = %v, want [id_ed25519_sk]", got)
	}
	if got := (&Host{Alias: "x"}).securityKeyNames(); got != nil {
		t.Errorf("no effective config should mean no keys, got %v", got)
	}
}

func TestConnectCardWaitsForTheSecurityKey(t *testing.T) {
	m := load(t, 100, 26)
	m.conn = newConnect("pve", m.pal)
	m.mode = modeConnect
	seq := m.conn.seq
	next, _ := m.updateConnect(tokenMsg{seq: seq, present: false})
	m = next.(Model)
	if !m.conn.waiting {
		t.Fatal("an absent key should put the card in waiting")
	}
	plain := ansi.Strip(m.View().Content)
	for _, want := range []string{"plug in your YubiKey", "try without"} {
		if !strings.Contains(plain, want) {
			t.Errorf("waiting card lacks %q:\n%s", want, plain)
		}
	}
	assertGrid(t, "connect-waiting", m)

	// A poll from before the wait was skipped must not restart anything.
	m = press(m, "enter")
	if m.conn.waiting || m.conn.seq == seq {
		t.Fatal("enter should leave the wait and start a new launch")
	}
	next, cmd := m.updateConnect(tokenMsg{seq: seq, present: false})
	m = next.(Model)
	if m.conn.waiting || cmd != nil {
		t.Error("a stale poll result was not ignored")
	}

	// The key shows up: the card goes back to connecting.
	m.conn.waiting = true
	next, _ = m.updateConnect(tokenMsg{seq: m.conn.seq, present: true})
	m = next.(Model)
	if m.conn.waiting || m.conn.steps[session.StepConnect].state != stepActive {
		t.Error("a present key should start ssh with a fresh card")
	}
}

func TestSocketsCloseWhenTheKeyGoes(t *testing.T) {
	m := load(t, 100, 26)
	m.sockets["pve"] = "/tmp/ssh-pve"
	m.keyWatching = true
	next, _ := m.onKeyState(false)
	m = next
	if m.keySeen || m.toast != "" {
		t.Fatal("sockets opened without the key must survive its absence")
	}
	next, _ = m.onKeyState(true)
	m = next
	if !m.keySeen {
		t.Fatal("a present key should be remembered")
	}
	next, cmd := m.onKeyState(false)
	m = next
	if m.keySeen || cmd == nil || !strings.Contains(m.toast, session.KeyRemoved) {
		t.Errorf("the key going away should close the sockets and say so, toast=%q", m.toast)
	}
	delete(m.sockets, "pve")
	next, cmd = m.onKeyState(true)
	if next.keyWatching || cmd != nil {
		t.Error("with no socket left the watch should stop")
	}
}

func TestAuthSummaryTrustsIdentitiesOnlyOverTheAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id_ed25519_sk"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A `Host *` above the stanza keeps 1Password as the agent even when
	// the stanza says IdentityAgent none: first value wins in ssh_config.
	onePassword := "/x/2BUA8C4S2C.com.1password/t/agent.sock"
	h := &Host{Alias: "podman", Eff: probe.Effective{
		"identitiesonly": {"yes"},
		"identityagent":  {onePassword},
		"identityfile":   {"~/.ssh/id_ed25519_sk"},
	}}
	if got := h.authSummary(); got != "YubiKey · id_ed25519_sk" {
		t.Errorf("authSummary = %q, want the YubiKey", got)
	}
	h.Eff["identitiesonly"] = []string{"no"}
	if got := h.authSummary(); got != "1Password agent · id_ed25519_sk as fallback" {
		t.Errorf("authSummary = %q, want 1Password with the key as fallback", got)
	}
}

func TestMasterRunQuitsOnceTheSocketIsUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	os.WriteFile(path, []byte(fixture), 0o600)
	m := New(path, nil, DefaultPalette(true), true).Master("pve", "/tmp/ssh-pve")
	if m.mode != modeList || !m.exitAfter {
		t.Fatal("berth master should skip the splash and exit when done")
	}
	next, _ := m.Update(loadCmd(path)())
	next, _ = next.(Model).Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)
	if m.conn == nil || !m.conn.master || m.conn.socket != "/tmp/ssh-pve" {
		t.Fatal("berth master should go straight to the master card")
	}
	next, cmd := m.updateConnect(sessionEventMsg{session.Event{Kind: session.EvExit, Code: 0}})
	if cmd == nil {
		t.Fatal("the socket being up should end a berth master run")
	}
	if _, quit := cmd().(tea.QuitMsg); !quit {
		t.Fatal("the socket being up should quit, not show the list")
	}
	if s := next.(Model).Summary(); !strings.Contains(s, "/tmp/ssh-pve") {
		t.Errorf("the summary should name the socket, got %q", s)
	}
}

func TestMasterCommandIsItsOwnSubcommand(t *testing.T) {
	if got := MasterCommand("pve"); !strings.Contains(got, "' master 'pve'") {
		t.Errorf("a master pane should run berth master:\n%s", got)
	}
}

func TestConfirmCardOpensOnNoAndNeedsAMoveForYes(t *testing.T) {
	size := func(c Confirm) Confirm {
		next, _ := c.Update(tea.WindowSizeMsg{Width: 72, Height: 13})
		return next.(Confirm)
	}
	key := func(c Confirm, k string) (Confirm, bool) {
		msg := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "right":
			msg = tea.KeyPressMsg{Code: tea.KeyRight}
		}
		next, cmd := c.Update(msg)
		return next.(Confirm), cmd != nil
	}
	fresh := func() Confirm {
		c := size(NewConfirm(DefaultPalette(true), "Claude", "db-1", "prod", "berth exec db-1 -- systemctl restart app"))
		next, _ := c.Update(confirmArmedMsg{})
		return next.(Confirm)
	}

	c := size(NewConfirm(DefaultPalette(true), "Claude", "db-1", "prod", "berth exec db-1 -- uptime"))
	if c, quit := key(c, "enter"); quit || c.Allowed() {
		t.Fatal("keys typed before the card settles must not answer it")
	}
	view := ansi.Strip(fresh().View().Content)
	for _, want := range []string{"PROD · db-1", "Claude asks to run a command on db-1", "tagged prod", "systemctl restart app", "No", "Yes"} {
		if !strings.Contains(view, want) {
			t.Errorf("the card lacks %q:\n%s", want, view)
		}
	}
	for i, l := range strings.Split(view, "\n") {
		if w := lipgloss.Width(l); w != 72 {
			t.Errorf("line %d is %d wide, want 72: %q", i, w, l)
		}
	}
	if c, quit := key(fresh(), "enter"); !quit || c.Allowed() {
		t.Error("enter on a fresh card is a no")
	}
	if c, quit := key(fresh(), "y"); quit || c.Allowed() {
		t.Error("no single key may mean yes")
	}
	c, _ = key(fresh(), "right")
	if c, quit := key(c, "enter"); !quit || !c.Allowed() {
		t.Error("moving to Yes then enter allows")
	}
	c, _ = key(fresh(), "right")
	if c, quit := key(c, "n"); !quit || c.Allowed() {
		t.Error("n refuses wherever the selection is")
	}
	if view := ansi.Strip(size(NewConfirm(DefaultPalette(true), "Claude", "", "", "berth exec $h -- uptime")).View().Content); !strings.Contains(view, "may be production") {
		t.Errorf("an unreadable host should say it may be production:\n%s", view)
	}
}

// `berth connect` and `berth master` open their card as soon as they can,
// which used to be before the host was known: no key check, no prod guard.
func TestDirectStartKnowsTheHostBeforeItLaunches(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	os.WriteFile(path, []byte(fixture), 0o600)
	sk := filepath.Join(dir, "id_ed25519_sk")
	os.WriteFile(sk, nil, 0o600)
	old := resolve
	resolve = func(string) (probe.Effective, error) {
		return probe.Effective{"identityfile": {sk, filepath.Join(dir, "id_missing_sk")}}, nil
	}
	t.Cleanup(func() { resolve = old })

	m := New(path, nil, DefaultPalette(true), true).Master("pve", filepath.Join(dir, "sock"))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)
	if m.conn != nil {
		t.Fatal("the card must not launch before the config is read")
	}
	if got := m.keyNames("pve"); len(got) != 1 || got[0] != "id_ed25519_sk" {
		t.Fatalf("an unresolved host should be asked about on the spot, got %v", got)
	}
	next, _ = m.Update(loadCmd(path)())
	m = next.(Model)
	if m.conn == nil || !m.conn.master {
		t.Fatal("the card should launch once the config is read")
	}
	if h := m.byAlias("pve"); h == nil || h.Eff != nil {
		t.Fatal("the test means to launch with the host known but not yet resolved")
	}
}

func TestSecretCardNeverDrawsTheValue(t *testing.T) {
	var m tea.Model = NewSecret(DefaultPalette(true), "Claude", "pve", "prod", "~/app/.env", "sets the line TOKEN=… in that file", "the \x1b[31mjoin\x1b[0m token", true)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 18})
	m, _ = m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if v, _ := m.(Secret).Value(); v != "" {
		t.Error("keys typed before the card is armed are not part of the secret")
	}
	m, _ = m.Update(confirmArmedMsg{})
	m, _ = m.Update(tea.PasteMsg{Content: "two\nlines\n"})
	if v, _ := m.(Secret).Value(); v != "" {
		t.Error("a one-line secret refuses a multi-line paste")
	}
	m, _ = m.Update(tea.PasteMsg{Content: "hunter2\r\n"})
	m, _ = m.Update(tea.KeyPressMsg{Code: 'Z', Text: "Z"})
	out := ansi.Strip(m.(Secret).render())
	if strings.Contains(out, "hunter2") || strings.Contains(out, "Z") && strings.Contains(out, "hunter") {
		t.Errorf("the value is on screen:\n%s", out)
	}
	for _, want := range []string{"Claude", "pve", "prod", "~/app/.env", "TOKEN=…", "join token", "8 characters"} {
		if !strings.Contains(out, want) {
			t.Errorf("card lacks %q:\n%s", want, out)
		}
	}
	if _, sent := m.(Secret).Value(); sent {
		t.Error("nothing is sent before enter")
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if v, sent := m.(Secret).Value(); !sent || v != "hunter2Z" {
		t.Errorf("enter sends the value, got %q sent=%v", v, sent)
	}
}
