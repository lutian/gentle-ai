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
	if want := "trust: initialized " + filepath.Join(root, ".gentle-ai", "trust.yaml") + "\ntrust: baseline recorded 0 existing violations in .gentle-ai/guardrails-baseline.txt\n"; initOut.String() != want {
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

func enableTrust(t *testing.T, root, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".gentle-ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gentle-ai", "trust.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeProjectFile(t *testing.T, root, rel, body string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunTrustCheckReportsViolationsAndFails(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/Panel.tsx", "useEffect(() => {}, [])\nconst a = 1 // why\n")
	writeProjectFile(t, root, "node_modules/x/index.js", "useEffect()\n")
	writeProjectFile(t, root, ".gitignore", "node_modules/\n")
	var out bytes.Buffer

	err := RunTrust([]string{"check", "--cwd", root}, &out)

	if err == nil || !strings.Contains(err.Error(), "2 guardrail violations") {
		t.Fatalf("RunTrust(check) error = %v, want 2 guardrail violations", err)
	}
	want := "web/Panel.tsx:1 react-no-use-effect: useEffect is banned; derive state or move the effect into an event handler or a data hook\n" +
		"web/Panel.tsx:2 no-code-comments: explanatory comments are banned; name the code so it explains itself (doc comments on public API are allowed)\n"
	if out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
}

func TestRunTrustCheckPassesCleanProject(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	var out bytes.Buffer

	if err := RunTrust([]string{"check", "--cwd", root}, &out); err != nil {
		t.Fatalf("RunTrust(check) error = %v", err)
	}

	if want := "trust check: 0 guardrail violations\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
}

func TestRunTrustCheckSkipsDisabledProject(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "useEffect()\n")
	var out bytes.Buffer

	if err := RunTrust([]string{"check", "--cwd", root}, &out); err != nil {
		t.Fatalf("RunTrust(check) error = %v", err)
	}

	if want := "trust check: skipped (trust layer disabled)\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
}

func TestRunTrustCheckJSON(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [no-code-comments]\n")
	writeProjectFile(t, root, "app/Screen.kt", "fun s() {\n    LaunchedEffect(Unit) {} // x\n}\n")
	var out bytes.Buffer

	err := RunTrust([]string{"check", "--cwd", root, "--json"}, &out)

	if err == nil {
		t.Fatal("RunTrust(check --json) error = nil, want violation failure")
	}
	want := `{"schema":"gentle-ai.trust-check/v1","violations":[{"path":"app/Screen.kt","line":2,"rule":"compose-no-side-effects","message":"LaunchedEffect/DisposableEffect are banned in screens; move the effect into the ViewModel"}]}` + "\n"
	if out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
}

func TestRunTrustCheckIgnoresTrackedButDeletedFiles(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "gone.ts", "export const a = 1\n")
	if out, err := exec.Command("git", "-C", root, "add", "gone.ts").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	if err := os.Remove(filepath.Join(root, "gone.ts")); err != nil {
		t.Fatal(err)
	}

	if err := RunTrust([]string{"check", "--cwd", root}, &bytes.Buffer{}); err != nil {
		t.Fatalf("RunTrust(check) error = %v", err)
	}
}

func gitRun(t *testing.T, root string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitAll(t *testing.T, root, message string) string {
	t.Helper()
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "commit", "-q", "-m", message)
	return gitRun(t, root, "rev-parse", "HEAD")
}

func runTrustCapture(args ...string) (string, error) {
	var out bytes.Buffer
	err := RunTrust(args, &out)
	return out.String(), err
}

func TestRunTrustInitRecordsBaselineThatCheckTolerates(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // one\nconst b = 2 // two\n")

	out, err := runTrustCapture("init", "--cwd", root)
	if err != nil {
		t.Fatalf("init error = %v", err)
	}
	if !strings.Contains(out, "trust: baseline recorded 2 existing violations in .gentle-ai/guardrails-baseline.txt\n") {
		t.Fatalf("init stdout = %q, want baseline summary", out)
	}
	baseline, err := os.ReadFile(filepath.Join(root, ".gentle-ai", "guardrails-baseline.txt"))
	if err != nil || !strings.Contains(string(baseline), "web/a.ts\tno-code-comments\t2\n") {
		t.Fatalf("baseline = %q, %v", baseline, err)
	}

	out, err = runTrustCapture("check", "--cwd", root)
	if err != nil || out != "trust check: 0 guardrail violations (2 baselined)\n" {
		t.Fatalf("check = %q, %v; want pass with 2 baselined", out, err)
	}

	writeProjectFile(t, root, "web/a.ts", "const a = 1 // one\nconst b = 2 // two\nconst c = 3 // three\n")
	out, err = runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(err.Error(), "3 guardrail violations") {
		t.Fatalf("check error = %v, want the whole grown key (3) blocking", err)
	}
	if strings.Count(out, "no-code-comments") != 3 {
		t.Fatalf("check stdout = %q, want the three lines of the grown key", out)
	}
}

func TestRunTrustBaselineTightenOnlyShrinks(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // one\nconst b = 2 // two\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // one\nconst b = 2\n")

	out, err := runTrustCapture("check", "--cwd", root)
	if err != nil || out != "trust check: 0 guardrail violations (1 baselined); the baseline can shrink by 1: run 'gentle-ai trust baseline --cwd "+root+" --tighten'\n" {
		t.Fatalf("check = %q, %v", out, err)
	}

	out, err = runTrustCapture("baseline", "--cwd", root, "--tighten")
	if err != nil || out != "trust baseline: tightened from 2 to 1 tolerated violations\n" {
		t.Fatalf("tighten = %q, %v", out, err)
	}
	baseline, _ := os.ReadFile(filepath.Join(root, ".gentle-ai", "guardrails-baseline.txt"))
	if !strings.Contains(string(baseline), "web/a.ts\tno-code-comments\t1\n") {
		t.Fatalf("baseline = %q, want count 1", baseline)
	}

	if _, err := runTrustCapture("baseline", "--cwd", root); err == nil || !strings.Contains(err.Error(), "--tighten") {
		t.Fatalf("baseline without --tighten error = %v, want refusal naming --tighten", err)
	}
}

func TestRunTrustCheckBlocksBaselineGrowthAgainstHead(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // one\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "enable trust")

	writeProjectFile(t, root, "web/b.ts", "const b = 1 // new\n")
	baselinePath := filepath.Join(root, ".gentle-ai", "guardrails-baseline.txt")
	content, _ := os.ReadFile(baselinePath)
	if err := os.WriteFile(baselinePath, append(content, []byte("web/b.ts\tno-code-comments\t1\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("check", "--cwd", root)

	if err == nil {
		t.Fatalf("check = %q, want baseline growth to block", out)
	}
	if want := ".gentle-ai/guardrails-baseline.txt baseline-growth: the baseline may only shrink: web/b.ts no-code-comments added with 1\n"; !strings.Contains(out, want) {
		t.Fatalf("check stdout = %q, want %q", out, want)
	}
}

func TestRunTrustCheckBlocksWeakenedGuardrailsAgainstHead(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "enable trust")

	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [react-no-use-effect]\n")
	out, err := runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, ".gentle-ai/trust.yaml guardrails-weakened: rule react-no-use-effect disabled\n") {
		t.Fatalf("check = %q, %v; want weakened rule", out, err)
	}

	enableTrust(t, root, "version: 1\nenabled: false\n")
	out, err = runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "guardrails-weakened: trust layer disabled (enabled: false)\n") {
		t.Fatalf("check = %q, %v; want disabling to block instead of skip", out, err)
	}

	if err := os.Remove(filepath.Join(root, ".gentle-ai", "trust.yaml")); err != nil {
		t.Fatal(err)
	}
	out, err = runTrustCapture("check", "--cwd", root)
	if err == nil || !strings.Contains(out, "guardrails-weakened: trust layer configuration removed\n") {
		t.Fatalf("check = %q, %v; want removal to block", out, err)
	}
}

func TestRunTrustCheckBaseRefCatchesCommittedWeakening(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	base := commitAll(t, root, "enable trust")
	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [no-code-comments]\n")
	commitAll(t, root, "weaken")

	if out, err := runTrustCapture("check", "--cwd", root); err != nil {
		t.Fatalf("check against HEAD = %q, %v; want pass because HEAD already holds the change", out, err)
	}
	out, err := runTrustCapture("check", "--cwd", root, "--base-ref", base)
	if err == nil || !strings.Contains(out, "guardrails-weakened: rule no-code-comments disabled\n") {
		t.Fatalf("check --base-ref = %q, %v; want weakened rule", out, err)
	}
	if _, err := runTrustCapture("check", "--cwd", root, "--base-ref", "no-such-ref"); err == nil || !strings.Contains(err.Error(), "no-such-ref") {
		t.Fatalf("check with unknown base ref error = %v, want refusal naming the ref", err)
	}
}

func TestRunTrustCheckAllowsBootstrapWhenBaseHasNoTrust(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // legacy\n")
	commitAll(t, root, "legacy project")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("check", "--cwd", root)

	if err != nil || out != "trust check: 0 guardrail violations (1 baselined)\n" {
		t.Fatalf("check = %q, %v; want bootstrap baseline accepted", out, err)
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

func TestRunTrustInitReplacesBaselineSymlinkWithoutTouchingItsTarget(t *testing.T) {
	root := newTrustGitRoot(t)
	outside := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(outside, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".gentle-ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".gentle-ai", "guardrails-baseline.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatalf("init error = %v", err)
	}

	if content, _ := os.ReadFile(outside); string(content) != "keep me\n" {
		t.Fatalf("symlink target = %q, want untouched", content)
	}
	if info, err := os.Lstat(link); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("baseline = %v, %v; want a regular file", info, err)
	}
}

func TestRunTrustInitRemovesConfigWhenBaselineCannotBeWritten(t *testing.T) {
	root := newTrustGitRoot(t)
	if err := os.MkdirAll(filepath.Join(root, ".gentle-ai", "guardrails-baseline.txt", "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := runTrustCapture("init", "--cwd", root)

	if err == nil || !strings.Contains(err.Error(), "gentle-ai trust init --cwd") {
		t.Fatalf("init error = %v, want failure naming the init rerun", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".gentle-ai", "trust.yaml")); !os.IsNotExist(statErr) {
		t.Fatalf("trust.yaml stat = %v, want removed so init can be rerun", statErr)
	}
}

func TestRunTrustCheckBlocksAStaleFeatureMap(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .gentle-ai/feature-map.yaml\n")
	writeProjectFile(t, root, "src/cart.ts", "export const cart = 1\n")
	writeProjectFile(t, root, ".gentle-ai/feature-map.yaml", "version: 1\nroots: [src]\nfeatures:\n  - name: cart\n    summary: Holds the items to buy\n    where: Header -> Cart icon\n    usage: Click the icon to see the items\n    paths: [src/cart.ts]\n")
	var out bytes.Buffer
	if err := RunTrust([]string{"check", "--cwd", root}, &out); err != nil {
		t.Fatalf("fresh map: err = %v, output %s", err, out.String())
	}

	writeProjectFile(t, root, "src/checkout.ts", "export const checkout = 1\n")
	out.Reset()
	err := RunTrust([]string{"check", "--cwd", root}, &out)

	if err == nil || !strings.Contains(out.String(), "src/checkout.ts") || !strings.Contains(out.String(), "feature-map-stale") {
		t.Fatalf("err = %v, output %s; want the uncovered file to block", err, out.String())
	}
	if err := RunTrust([]string{"baseline", "--cwd", root, "--tighten"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if baseline, _ := os.ReadFile(filepath.Join(root, ".gentle-ai", "guardrails-baseline.txt")); strings.Contains(string(baseline), "feature-map-stale") {
		t.Fatalf("the baseline absorbed a stale map: %s", baseline)
	}
}
