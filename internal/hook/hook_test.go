package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testEnvs(cfg, alias string) (string, bool) {
	env, ok := map[string]string{"db-1": "prod", "web-1": "prod", "stage-1": "staging", "nas": ""}[alias]
	return env, ok
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{"ssh nas uptime", deny},
		{"/opt/homebrew/bin/ssh nas", deny},
		{"cd /tmp && ssh nas uptime", deny},
		{"echo hi | ssh nas 'cat > f'", deny},
		{"FOO=1 ssh nas", deny},
		{"sudo -n ssh nas", deny},
		{"timeout 10 ssh nas", deny},
		{"echo $(ssh nas hostname)", deny},
		{`echo "up: $(ssh nas uptime)"`, deny},
		{"echo `ssh nas hostname`", deny},
		{"bash -c 'ssh nas uptime'", deny},
		{"bash -lc \"ssh nas uptime\"", deny},
		{"for h in a b; do ssh $h uptime; done", deny},
		{"if ssh nas true; then echo ok; fi", deny},
		{"scp f nas:/tmp/", deny},
		{"sftp nas", deny},
		{"rsync -av ./dist/ nas:/srv/www/", deny},
		{"rsync -av -e ssh ./dist/ deploy@nas:/srv/www/", deny},
		{"berth exec nas -- uptime; ssh nas uptime", deny},

		{"ssh -V", ""},
		{"ssh -G nas", ""},
		{"ssh-keygen -lf ~/.ssh/id_ed25519.pub", ""},
		{"git push origin main", ""},
		{"grep -r ssh .", ""},
		{"echo 'ssh nas uptime'", ""},
		{"echo ssh", ""},
		{"ls # ssh nas", ""},
		{"cat > notes.md <<'EOF'\nssh nas uptime\nEOF", ""},
		{"rsync -av ./a/ ./b/", ""},
		{"rsync -av /src/ /dst/", ""},
		{"rsync -av -e 'berth exec' ./dist/ nas:/srv/www/", ""},
		{"rsync -ave 'berth exec' ./dist/ nas:/srv/www/", ""},
		{"rsync --rsh='berth exec' nas:/var/log/app.log .", ""},
		{"berth ls -l", ""},
		{"berth exec nas -- uptime", ""},
		{"berth exec stage-1 -- systemctl status app", ""},
		{"berth exec unknown-host -- uptime", ""},
		{"berth exec nas -- 'ssh -V'", ""},

		{"berth exec db-1 -- uptime", ask},
		{"berth exec db-1 uptime", ask},
		{"berth -config /tmp/c exec db-1 -- uptime", ask},
		{"cd /tmp && berth exec web-1 -- df -h | tail -1", ask},
		{"berth exec nas -- uptime && berth exec db-1 -- uptime", ask},
		{"for h in $(berth ls); do berth exec $h -- uptime; done", ask},
		{`berth exec "$HOST" -- uptime`, ask},
		{"berth ls | xargs -I{} berth exec {} -- uptime", ask},
		{"berth ls | xargs -n1 berth exec", ask},
		{"rsync -av -e 'berth exec' ./dist/ deploy@web-1:/srv/www/", ask},
		{"bash -c 'berth exec db-1 -- uptime'", ask},
	} {
		if got := Check(tc.line, testEnvs).Decision; got != tc.want {
			t.Errorf("%q: decision %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestRunReadsTheConfigAndSpeaksTheHookProtocol(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host db-1\n    # tags: prod\n    HostName 203.0.113.11\n\nHost nas\n    HostName 192.168.1.20\n"), 0o600)
	var prompt Prompter
	run := func(tool, command string) string {
		in, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]string{"command": command}})
		var out bytes.Buffer
		if code := Run(bytes.NewReader(in), &out, cfg, prompt); code != 0 {
			t.Fatalf("%q: exit %d, a hook must not fail the call", command, code)
		}
		return out.String()
	}
	decision := func(out string) string {
		var resp struct {
			H struct {
				Event    string `json:"hookEventName"`
				Decision string `json:"permissionDecision"`
				Reason   string `json:"permissionDecisionReason"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil || resp.H.Event != "PreToolUse" || resp.H.Reason == "" {
			t.Fatalf("not a PreToolUse answer: %q", out)
		}
		return resp.H.Decision
	}
	if out := run("Bash", "berth exec nas -- uptime"); out != "" {
		t.Errorf("an ordinary host should pass in silence, got %q", out)
	}
	if out := run("Read", "ssh nas"); out != "" {
		t.Errorf("only Bash calls are read, got %q", out)
	}
	if got := decision(run("Bash", "berth exec db-1 -- uptime")); got != ask {
		t.Errorf("prod host: %q, want ask", got)
	}
	// With a screen of berth's own, the question never reaches Claude Code.
	var asked Verdict
	prompt = func(v Verdict, command string) Answer { asked = v; return Yes }
	if out := run("Bash", "berth exec db-1 -- uptime"); out != "" || asked.Alias != "db-1" || asked.Env != "prod" {
		t.Errorf("a yes in berth should pass in silence, got %q after asking %+v", out, asked)
	}
	prompt = func(Verdict, string) Answer { return No }
	if out := run("Bash", "berth exec db-1 -- uptime"); decision(out) != deny || !strings.Contains(out, "refused") {
		t.Errorf("a no in berth should deny and say who refused, got %q", out)
	}
	prompt = func(Verdict, string) Answer { return Unavailable }
	if got := decision(run("Bash", "berth exec db-1 -- uptime")); got != ask {
		t.Errorf("with nowhere to ask, Claude Code's prompt is the fallback: %q", got)
	}
	out := run("Bash", "ssh nas uptime")
	if got := decision(out); got != deny || !strings.Contains(out, "berth exec") {
		t.Errorf("direct ssh: %q, want a deny that names berth exec", out)
	}
}
