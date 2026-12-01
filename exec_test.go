package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGuardIsNotArmedWithoutTheKey(t *testing.T) {
	calls := 0
	code := runGuard([]string{"pve", "/nonexistent"}, func() bool { calls++; return false })
	if code != 0 || calls != 1 {
		t.Errorf("a key absent at the start should not be watched: code=%d calls=%d", code, calls)
	}
}

func TestGuardEndsWithTheSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "sock")
	os.WriteFile(sock, nil, 0o600)
	calls := 0
	code := runGuard([]string{"pve", sock}, func() bool {
		if calls++; calls == 1 {
			os.Remove(sock) // the master exits on its own
		}
		return true
	})
	if code != 0 || calls != 1 {
		t.Errorf("the guard should stop once the socket is gone: code=%d calls=%d", code, calls)
	}
}

func TestExecRefusesAHostTheConfigDoesNotName(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host nas\n    HostName 192.168.1.20\n"), 0o600)
	if code := runExec(cfg, []string{"elsewhere.example.org", "--", "uptime"}); code != exitSSH {
		t.Errorf("an unknown alias should fail before ssh runs, got exit %d", code)
	}
	if code := runExec(cfg, []string{"nas"}); code != 2 {
		t.Errorf("no command is a usage error, got exit %d", code)
	}
}
