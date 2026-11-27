//go:build unix

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The drivers send SIGINT to the test process themselves, so the signal
// arrives only after trust run started listening for it.

func TestRunTrustRunStopsDriversOnInterrupt(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\ndrivers:\n  - name: slow\n    kind: command\n    run: [sh, -c, 'kill -INT $PPID; sleep 30']\n")

	start := time.Now()
	out, err := runTrustCapture("run", "--cwd", root, "--feature", "items")

	if time.Since(start) > 10*time.Second {
		t.Fatalf("run took %s, want it stopped by the interrupt", time.Since(start))
	}
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("run = %q, %v; want an interrupted failure", out, err)
	}
}

func TestRunTrustRunReportsAnInterruptBetweenDriversAsNotPassed(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\ndrivers:\n  - name: first\n    kind: command\n    run: [sh, -c, 'kill -INT $PPID']\n  - name: second\n    kind: command\n    run: [sleep, '30']\n")

	out, err := runTrustCapture("run", "--cwd", root, "--feature", "items", "--json")

	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("run = %q, %v; want an interrupted failure", out, err)
	}
	var report struct {
		Passed      bool   `json:"passed"`
		Interrupted bool   `json:"interrupted"`
		Artifacts   string `json:"artifacts"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("stdout = %q: %v", out, err)
	}
	if report.Passed || !report.Interrupted {
		t.Fatalf("report = %+v, want passed false and interrupted true", report)
	}
	saved, err := os.ReadFile(filepath.Join(report.Artifacts, "report.json"))
	if err != nil || !strings.Contains(string(saved), `"passed": false`) || !strings.Contains(string(saved), `"interrupted": true`) {
		t.Fatalf("report.json = %s, %v", saved, err)
	}
}
