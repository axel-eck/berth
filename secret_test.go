package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runRemote runs what the host would, here, with HOME pointed at dir.
func runRemote(t *testing.T, r secretReq, home, value string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", r.remote())
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.Stdin = strings.NewReader(r.data(value))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v: %s", r.remote(), err, out)
	}
}

func TestSecretBecomesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "it's a token")
	runRemote(t, secretReq{alias: "nas", path: path}, dir, "s3cr3t $(id) `id`")
	got, _ := os.ReadFile(path)
	if string(got) != "s3cr3t $(id) `id`\n" {
		t.Errorf("file is %q", got)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("a new secret file should be private, got %v", st.Mode().Perm())
	}
	runRemote(t, secretReq{alias: "nas", path: path, bare: true}, dir, "bare")
	if got, _ := os.ReadFile(path); string(got) != "bare" {
		t.Errorf("-n should leave no newline, got %q", got)
	}
	runRemote(t, secretReq{alias: "nas", path: path, appendTo: true}, dir, "more")
	if got, _ := os.ReadFile(path); string(got) != "baremore\n" {
		t.Errorf("append gave %q", got)
	}
}

func TestSecretSetsAKeyInPlace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	os.WriteFile(path, []byte("A=1\nTOKEN=old\nTOKEN_2=keep\nB=2\nTOKEN=dup\n"), 0o640)
	r := secretReq{alias: "nas", path: "~/.env", key: "TOKEN"}
	runRemote(t, r, dir, `p&ss\w"rd='x' = y`)
	got, _ := os.ReadFile(path)
	want := "A=1\nTOKEN=p&ss\\w\"rd='x' = y\nTOKEN_2=keep\nB=2\n"
	if string(got) != want {
		t.Errorf("file is %q, want %q", got, want)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Errorf("an existing file keeps its mode, got %v", st.Mode().Perm())
	}
	fresh := filepath.Join(dir, "new.env")
	runRemote(t, secretReq{alias: "nas", path: fresh, key: "K"}, dir, "v")
	if got, _ := os.ReadFile(fresh); string(got) != "K=v\n" {
		t.Errorf("a missing file should be created with the line, got %q", got)
	}
}

func TestSecretRefusesBadRequests(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host nas\n    HostName 192.168.1.20\n"), 0o600)
	for _, args := range [][]string{
		{"nas"},
		{"nas", "dir/"},
		{"-key", "A B", "nas", "f"},
		{"-key", "A", "-append", "nas", "f"},
	} {
		if code := runSecret(cfg, args); code != 2 {
			t.Errorf("%v should be a usage error, got exit %d", args, code)
		}
	}
	if code := runSecret(cfg, []string{"elsewhere", "f"}); code != exitSSH {
		t.Errorf("an unknown alias should fail before anything is asked, got exit %d", code)
	}
}
