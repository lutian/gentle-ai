package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const e2eTrust = "version: 1\nenabled: true\ne2e_tests: [\"tests/e2e/**/*.py\"]\ndrivers:\n  - name: add-name\n    kind: playwright\n    app: web\n    flow: web/e2e/add-name.spec.ts\n"

func e2eProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, e2eTrust)
	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "expect(list).toHaveText(['Ada', 'Grace'])\n")
	writeProjectFile(t, root, "tests/e2e/test_checkout.py", "assert total == 10\n")
	writeProjectFile(t, root, "odd/tasks/web.md", "## Specs\n- S1 — Names are appended.\n- S2 — Names are sorted.\n")
	commitAll(t, root, "init")
	return root
}

func trustCheck(t *testing.T, root string, extra ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := RunTrust(append([]string{"check", "--cwd", root}, extra...), &out)
	return out.String(), err
}

func TestRunTrustCheckBlocksAnUnjustifiedE2ETestChange(t *testing.T) {
	root := e2eProject(t)
	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "expect(list).toHaveText(['Grace', 'Ada'])\n")
	if err := os.Remove(filepath.Join(root, "tests", "e2e", "test_checkout.py")); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "tests/e2e/test_new.py", "assert True\n")

	out, err := trustCheck(t, root)

	for _, want := range []string{
		"web/e2e/add-name.spec.ts e2e-test-changed: existing E2E test edited without a justification; add it to .gentle-ai/test-changes.yaml with the S# that requires the change",
		"tests/e2e/test_checkout.py e2e-test-changed: existing E2E test deleted without a justification",
	} {
		if err == nil || !strings.Contains(out, want) {
			t.Fatalf("err = %v, output:\n%s\nwant %q", err, out, want)
		}
	}
	if strings.Contains(out, "test_new.py") {
		t.Fatalf("a new test must not need a justification:\n%s", out)
	}
}

func TestRunTrustCheckAcceptsAJustifiedE2ETestChange(t *testing.T) {
	root := e2eProject(t)
	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "expect(list).toHaveText(['Ada', 'Grace', 'Linus'])\n")
	writeProjectFile(t, root, ".gentle-ai/test-changes.yaml", "version: 1\nchanges:\n  - path: web/e2e/add-name.spec.ts\n    spec: odd/tasks/web.md#S2\n    reason: S2 sorts the names, so the expected order changes\n")

	if out, err := trustCheck(t, root); err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

func TestRunTrustCheckRejectsAJustificationThatNamesNoSpec(t *testing.T) {
	root := e2eProject(t)
	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "changed\n")
	writeProjectFile(t, root, ".gentle-ai/test-changes.yaml", "version: 1\nchanges:\n  - path: web/e2e/add-name.spec.ts\n    spec: odd/tasks/web.md#S9\n    reason: because\n")

	out, err := trustCheck(t, root)

	if err == nil || !strings.Contains(out, "web/e2e/add-name.spec.ts e2e-test-changed: the justification names odd/tasks/web.md#S9, which does not exist") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

func TestRunTrustCheckNeedsAFreshJustificationForEachChange(t *testing.T) {
	root := e2eProject(t)
	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "first change\n")
	writeProjectFile(t, root, ".gentle-ai/test-changes.yaml", "version: 1\nchanges:\n  - path: web/e2e/add-name.spec.ts\n    spec: odd/tasks/web.md#S2\n    reason: S2\n")
	commitAll(t, root, "justified change")

	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "second change\n")
	out, err := trustCheck(t, root)

	if err == nil || !strings.Contains(out, "web/e2e/add-name.spec.ts e2e-test-changed: existing E2E test edited without a justification") {
		t.Fatalf("an old justification must not cover a new edit: err = %v, output %s", err, out)
	}
}

func TestRunTrustCheckCountsDroppingAnE2ETestGlobAsWeakening(t *testing.T) {
	root := e2eProject(t)
	enableTrust(t, root, strings.Replace(e2eTrust, "e2e_tests: [\"tests/e2e/**/*.py\"]\n", "", 1))

	out, err := trustCheck(t, root)

	if err == nil || !strings.Contains(out, "guardrails-weakened: e2e_tests tests/e2e/**/*.py removed") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

func TestRunTrustCheckCommittedModeReadsTheJustificationFromHEAD(t *testing.T) {
	root := e2eProject(t)
	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "committed edit\n")
	commitAll(t, root, "edit without justification")
	base := gitRun(t, root, "rev-parse", "HEAD~1")
	writeProjectFile(t, root, ".gentle-ai/test-changes.yaml", "version: 1\nchanges:\n  - path: web/e2e/add-name.spec.ts\n    spec: odd/tasks/web.md#S2\n    reason: only on disk\n")

	var out bytes.Buffer
	err := runTrustCheck(root, trustOptions{baseRef: base, trackedOnly: true}, &out)

	if err == nil || !strings.Contains(out.String(), "web/e2e/add-name.spec.ts e2e-test-changed: existing E2E test edited without a justification") {
		t.Fatalf("an uncommitted justification must not cover a committed edit: err = %v, output %s", err, out.String())
	}
}

func TestRunTrustCheckTreatsTestNamesLiterally(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\ne2e_tests: [\"tests/test_\\\\[a\\\\].py\"]\n")
	writeProjectFile(t, root, "tests/test_[a].py", "assert 1\n")
	writeProjectFile(t, root, "tests/test_a.py", "assert 1\n")
	commitAll(t, root, "init")
	writeProjectFile(t, root, "tests/test_a.py", "assert 2\n")

	out, err := trustCheck(t, root)

	if err != nil || strings.Contains(out, "e2e-test-changed") {
		t.Fatalf("err = %v, output %s; tests/test_a.py is not an E2E test, only tests/test_[a].py is", err, out)
	}
}

func TestRunTrustCheckRefusesAnUnreadableBaseJustificationFile(t *testing.T) {
	root := e2eProject(t)
	writeProjectFile(t, root, ".gentle-ai/test-changes.yaml", "version: [\n")
	commitAll(t, root, "broken justifications")
	writeProjectFile(t, root, "web/e2e/add-name.spec.ts", "edit\n")
	writeProjectFile(t, root, ".gentle-ai/test-changes.yaml", "version: 1\nchanges:\n  - path: web/e2e/add-name.spec.ts\n    spec: odd/tasks/web.md#S2\n    reason: S2\n")

	_, err := trustCheck(t, root)

	if err == nil || !strings.Contains(err.Error(), ".gentle-ai/test-changes.yaml at HEAD") || !strings.Contains(err.Error(), "--base-ref") {
		t.Fatalf("err = %v, want a refusal naming the unreadable base file and --base-ref", err)
	}
}
