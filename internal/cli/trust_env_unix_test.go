//go:build unix

package cli

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunTrustRunStopsDriversOnInterrupt(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\ndrivers:\n  - name: slow\n    kind: command\n    run: [sleep, '30']\n")
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()

	start := time.Now()
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "items")

	if time.Since(start) > 10*time.Second {
		t.Fatalf("run took %s, want it stopped by the interrupt", time.Since(start))
	}
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("run = %q, %v; want an interrupted failure", out, err)
	}
}
