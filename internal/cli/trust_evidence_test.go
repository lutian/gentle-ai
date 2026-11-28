package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const evidenceSpec = "# Items\n\n## Specs\n- S1 — `GET /items/{id}` returns that item.\n- S2 — The web form adds a name at the end of the list.\n- S3 — The README explains how to run the API.\n"

// evidenceProject has two drivers linked to S1 and S2 by the feature map;
// S3 is not drivable.
func evidenceProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .gentle-ai/feature-map.yaml\ndrivers:\n  - name: items\n    kind: http\n    flow: app/items.yaml\n  - name: web\n    kind: playwright\n    app: app\n    flow: app/e2e/add.spec.ts\n")
	writeProjectFile(t, root, ".gentle-ai/feature-map.yaml", `version: 1
roots: [app]
features:
  - name: items
    summary: Items API
    where: app/items.yaml
    usage: GET /items/{id}
    paths: [app/items.yaml]
    specs: [odd/tasks/items.md#S1]
    drivers: [items]
  - name: web
    summary: Name form
    where: app/e2e
    usage: Home -> Add name
    paths: [app/e2e/**]
    specs: [odd/tasks/items.md#S2]
    drivers: [web]
`)
	writeProjectFile(t, root, "app/items.yaml", "base_url: http://x\nsteps: []\n")
	writeProjectFile(t, root, "app/e2e/add.spec.ts", "test\n")
	writeProjectFile(t, root, "odd/tasks/items.md", evidenceSpec)
	writeProjectFile(t, root, ".gentle-ai/unproven-specs.yaml", "version: 1\nspecs:\n  - spec: odd/tasks/items.md#S3\n    reason: documentation only, no behavior to drive\n")
	commitAll(t, root, "init")
	return root
}

// writeRun stores a trust run report for feature ci, as trust run does.
func writeRun(t *testing.T, root string, at time.Time, results ...trust.DriverResult) string {
	t.Helper()
	state, err := trustStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, "runs", "ci", at.UTC().Format("20060102T150405.000000000Z"))
	passed := true
	for i, r := range results {
		passed = passed && r.Passed
		for j, a := range r.Artifacts {
			full := filepath.Join(dir, a)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			results[i].Artifacts[j] = full
		}
	}
	encoded, _ := json.Marshal(trustRunReport{Schema: "gentle-ai.trust-run/v1", Feature: "ci", Commit: gitRun(t, root, "rev-parse", "HEAD"), Passed: passed, Artifacts: dir, Results: results})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func passingRun(t *testing.T, root string) string {
	t.Helper()
	return writeRun(t, root, time.Now().Add(time.Second),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}, Seconds: 0.4},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.log", "web-results/add/video.webm", "web-results/add/test-finished-1.png"}, Seconds: 3.2})
}

func runEvidence(t *testing.T, root string, extra ...string) (string, error) {
	t.Helper()
	return runTrustCapture(append([]string{"evidence", "--cwd", root, "--feature", "ci", "--spec", "odd/tasks/items.md"}, extra...)...)
}

func evidenceFile(t *testing.T, out string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if path, ok := strings.CutPrefix(line, "evidence: complete, wrote "); ok {
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return string(content)
		}
	}
	t.Fatalf("output names no evidence file:\n%s", out)
	return ""
}

func TestRunTrustEvidenceWritesThePackageWhenEveryPartIsThere(t *testing.T) {
	root := evidenceProject(t)
	run := passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	content := evidenceFile(t, out)
	for _, want := range []string{
		"## Specs (odd/tasks/items.md)",
		"- [x] S1 — proven by items (http)",
		"- [x] S2 — proven by web (playwright)",
		"- [x] S3 — not drivable: documentation only, no behavior to drive",
		"| items | http | PASS | 0.4s |",
		"web-results/add/video.webm",
		"web-results/add/test-finished-1.png",
		"trust check: 0 guardrail violations",
		"## Risk\n\nRisk: none",
		filepath.Base(run),
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("evidence is missing %q:\n%s", want, content)
		}
	}
	if !strings.Contains(out, "wrote "+filepath.Join(gitRun(t, root, "rev-parse", "--absolute-git-dir"), "gentle-ai", "trust", "evidence", "ci")+string(filepath.Separator)) {
		t.Fatalf("evidence written outside the git directory: %s", out)
	}
}

func TestRunTrustEvidenceListsEveryMissingPartAndWritesNothing(t *testing.T) {
	root := evidenceProject(t)
	if err := os.Remove(filepath.Join(root, ".gentle-ai", "unproven-specs.yaml")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "drop the justification")
	writeRun(t, root, time.Now().Add(time.Second),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Artifacts: []string{"items.log"}},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.log"}})

	out, err := runEvidence(t, root)

	if err == nil || !strings.Contains(err.Error(), "3 mandatory parts are missing") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	for _, want := range []string{
		"missing: S3 is not proven: no passing driver is linked to odd/tasks/items.md#S3 in the feature map; link a driver to it or justify it in .gentle-ai/unproven-specs.yaml",
		"missing: driver web (playwright) recorded no video or screenshot; check its artifacts in ",
		"missing: the risk summary; pass --risk with 'Risk: none' or the high-risk items this change touches",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "evidence: complete") {
		t.Fatalf("an incomplete package was reported complete:\n%s", out)
	}
	state, _ := trustStateDir(root)
	if _, err := os.Stat(filepath.Join(state, "evidence")); !os.IsNotExist(err) {
		t.Fatalf("an incomplete package was written: %v", err)
	}
}

func TestRunTrustEvidenceNeedsAPassingRunOfTheCurrentCommit(t *testing.T) {
	root := evidenceProject(t)
	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err == nil || !strings.Contains(out, "missing: a trust run of feature ci; run 'gentle-ai trust run --cwd "+root+" --feature ci'") {
		t.Fatalf("no run: err = %v, output %s", err, out)
	}

	tested := gitRun(t, root, "rev-parse", "--short=12", "HEAD")
	passingRun(t, root)
	writeProjectFile(t, root, "app/items.yaml", "base_url: http://later\nsteps: []\n")
	commitAll(t, root, "change after the run")
	head := gitRun(t, root, "rev-parse", "--short=12", "HEAD")
	if out, err := runEvidence(t, root, "--risk", "Risk: none"); err == nil || !strings.Contains(out, "missing: a trust run of the current commit; the latest run tested "+tested+", not HEAD "+head) {
		t.Fatalf("stale run: err = %v, output %s", err, out)
	}

	writeRun(t, root, time.Now().Add(time.Second),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: false, Detail: `step "get": json field id = 2, want 1`},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.webm"}})
	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err == nil || !strings.Contains(out, "missing: a passing trust run; items failed: step \"get\": json field id = 2, want 1") || !strings.Contains(out, "missing: S1 is not proven") {
		t.Fatalf("failed run: err = %v, output %s", err, out)
	}
}

func TestRunTrustEvidenceNeedsCleanGuardrails(t *testing.T) {
	root := evidenceProject(t)
	writeProjectFile(t, root, "app/unmapped.py", "x = 1\n")
	commitAll(t, root, "add a file no feature covers")
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil || !strings.Contains(out, "missing: a clean guardrail report; trust check reports 1 guardrail violation") || !strings.Contains(out, "app/unmapped.py feature-map-stale") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

func TestRunTrustEvidenceRefusesUncommittedChanges(t *testing.T) {
	root := evidenceProject(t)
	passingRun(t, root)
	writeProjectFile(t, root, "app/items.yaml", "edited\n")

	_, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") || !strings.Contains(err.Error(), "commit them") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTrustEvidenceRefusesASpecFileWithoutSpecs(t *testing.T) {
	root := evidenceProject(t)
	passingRun(t, root)

	out, err := runTrustCapture("evidence", "--cwd", root, "--feature", "ci", "--spec", "app/items.yaml", "--risk", "Risk: none")

	if err == nil || !strings.Contains(out, "missing: a spec checklist; app/items.yaml lists no specs such as '- S1 — ...'") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	if _, err := runTrustCapture("evidence", "--cwd", root, "--feature", "ci"); err == nil || !strings.Contains(err.Error(), "usage: gentle-ai trust evidence") {
		t.Fatalf("no --spec: err = %v", err)
	}
}

func TestRunTrustEvidenceRejectsARunOfUncommittedChanges(t *testing.T) {
	root := evidenceProject(t)
	dir := passingRun(t, root)
	report := filepath.Join(dir, "report.json")
	content, _ := os.ReadFile(report)
	if err := os.WriteFile(report, []byte(strings.Replace(string(content), `"passed":true`, `"dirty":true,"passed":true`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil || !strings.Contains(out, "missing: a trust run of the current commit; the latest run tested uncommitted changes") || !strings.Contains(out, "add the files drivers write to .gitignore") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

func TestRunTrustEvidenceRefusesUntrackedFiles(t *testing.T) {
	root := evidenceProject(t)
	passingRun(t, root)
	writeProjectFile(t, root, "app/new.yaml", "new\n")

	_, err := runEvidence(t, root, "--risk", "Risk: none")

	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTrustEvidenceRefusesAnUnusableBaseRef(t *testing.T) {
	root := evidenceProject(t)
	passingRun(t, root)

	out, err := runEvidence(t, root, "--risk", "Risk: none", "--base-ref", "no-such-ref")

	if err == nil || strings.Contains(out, "evidence: complete") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}

func TestRunTrustEvidenceAcceptsARealTrustRun(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nfeature_map: .gentle-ai/feature-map.yaml\ndrivers:\n  - name: unit\n    kind: command\n    run: [sh, -c, \"test -f app/main.sh\"]\n")
	writeProjectFile(t, root, ".gentle-ai/feature-map.yaml", "version: 1\nroots: [app]\nfeatures:\n  - name: main\n    summary: Main\n    where: app/main.sh\n    usage: sh app/main.sh\n    paths: [app/**]\n    specs: [odd/tasks/f.md#S1]\n    drivers: [unit]\n")
	writeProjectFile(t, root, "app/main.sh", "echo hi\n")
	writeProjectFile(t, root, "odd/tasks/f.md", "# F\n\n## Specs\n- S1 — app/main.sh exists.\n")
	commitAll(t, root, "init")
	if out, err := runTrustCapture("run", "--cwd", root, "--feature", "f"); err != nil {
		t.Fatalf("trust run: err = %v, output %s", err, out)
	}

	out, err := runTrustCapture("evidence", "--cwd", root, "--feature", "f", "--spec", "odd/tasks/f.md", "--risk", "Risk: none")

	if err != nil || !strings.Contains(evidenceFile(t, out), "- [x] S1 — proven by unit (command)") {
		t.Fatalf("err = %v, output %s", err, out)
	}
}
