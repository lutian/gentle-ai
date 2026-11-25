package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func newTrustGitRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}

func TestRunTrustStatusReportsDisabledWithoutConfig(t *testing.T) {
	root := newTrustGitRoot(t)
	var out bytes.Buffer

	if err := RunTrust([]string{"status", "--cwd", root}, &out); err != nil {
		t.Fatalf("RunTrust(status) error = %v", err)
	}

	if want := "trust: disabled (no .gentle-ai/trust.yaml; run 'gentle-ai trust init --cwd <project-root>')\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
	if _, err := os.Stat(filepath.Join(root, ".gentle-ai")); !os.IsNotExist(err) {
		t.Fatalf("status created .gentle-ai: %v", err)
	}
}

func TestRunTrustInitThenStatusReportsEnabled(t *testing.T) {
	root := newTrustGitRoot(t)
	var initOut bytes.Buffer

	if err := RunTrust([]string{"init", "--cwd", root}, &initOut); err != nil {
		t.Fatalf("RunTrust(init) error = %v", err)
	}
	if want := "trust: initialized " + filepath.Join(root, ".gentle-ai", "trust.yaml") + "\n"; initOut.String() != want {
		t.Fatalf("init stdout = %q, want %q", initOut.String(), want)
	}

	var statusOut bytes.Buffer
	if err := RunTrust([]string{"status", "--cwd", root}, &statusOut); err != nil {
		t.Fatalf("RunTrust(status) error = %v", err)
	}
	if want := "trust: enabled (.gentle-ai/trust.yaml, version 1)\n"; statusOut.String() != want {
		t.Fatalf("status stdout = %q, want %q", statusOut.String(), want)
	}
}

func TestRunTrustStatusReportsExplicitlyDisabledConfig(t *testing.T) {
	root := newTrustGitRoot(t)
	if err := os.MkdirAll(filepath.Join(root, ".gentle-ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gentle-ai", "trust.yaml"), []byte("version: 1\nenabled: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer

	if err := RunTrust([]string{"status", "--cwd", root}, &out); err != nil {
		t.Fatalf("RunTrust(status) error = %v", err)
	}

	if want := "trust: disabled (.gentle-ai/trust.yaml sets enabled: false)\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
}

func TestRunTrustStatusFailsWithoutOutputOnMalformedConfig(t *testing.T) {
	root := newTrustGitRoot(t)
	if err := os.MkdirAll(filepath.Join(root, ".gentle-ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gentle-ai", "trust.yaml"), []byte("version: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer

	err := RunTrust([]string{"status", "--cwd", root}, &out)

	if err == nil || out.Len() != 0 {
		t.Fatalf("RunTrust(status) = %v with stdout %q, want error and no stdout", err, out.String())
	}
}

func TestRunTrustInitRefusesSecondRun(t *testing.T) {
	root := newTrustGitRoot(t)
	if err := RunTrust([]string{"init", "--cwd", root}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	err := RunTrust([]string{"init", "--cwd", root}, &bytes.Buffer{})

	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second init error = %v, want already exists", err)
	}
}

func TestRunTrustRejectsNonRootAndUnknownUsage(t *testing.T) {
	root := newTrustGitRoot(t)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"subdirectory":    {"init", "--cwd", sub},
		"missing cwd":     {"init"},
		"unknown command": {"merge", "--cwd", root},
		"extra argument":  {"status", "--cwd", root, "--force"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := RunTrust(args, &out); err == nil {
				t.Fatalf("RunTrust(%v) error = nil, want refusal", args)
			}
			if out.Len() != 0 {
				t.Fatalf("refusal wrote stdout %q", out.String())
			}
		})
	}
	if _, err := os.Stat(filepath.Join(sub, ".gentle-ai")); !os.IsNotExist(err) {
		t.Fatalf("refused init created config in subdirectory: %v", err)
	}
}

func TestRunTrustHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"-h"}, {"help"}} {
		var out bytes.Buffer
		if err := RunTrust(args, &out); err != nil {
			t.Fatalf("RunTrust(%v) error = %v", args, err)
		}
		if out.String() != trustHelp {
			t.Fatalf("RunTrust(%v) stdout = %q, want trust help", args, out.String())
		}
	}
}
