//go:build unix

package trust

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func childPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		content, err := os.ReadFile(path)
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(content))); err == nil && convErr == nil && pid > 0 {
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("child pid never written to %s", path)
	return 0
}

func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func waitDead(pid int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !alive(pid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestCommandDriverTimeoutKillsBackgroundChildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	spec := DriverSpec{Name: "spawner", Kind: DriverCommand, Run: []string{"sh", "-c", "sleep 30 & echo $! > " + pidFile + "; sleep 30"}, Timeout: "300ms"}

	RunDriver(context.Background(), RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	pid := childPID(t, pidFile)
	if !waitDead(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("background child %d still running after the timeout", pid)
	}
}

func TestCommandDriverKillsChildrenLeftBehindOnSuccess(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	spec := DriverSpec{Name: "leaker", Kind: DriverCommand, Run: []string{"sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $! > " + pidFile}}

	result := RunDriver(context.Background(), RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	if !result.Passed {
		t.Fatalf("result = %#v, want pass", result)
	}
	pid := childPID(t, pidFile)
	if !waitDead(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("background child %d still running after the driver passed", pid)
	}
}
