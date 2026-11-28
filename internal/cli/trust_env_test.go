package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type composeCall struct {
	dir  string
	args []string
	env  map[string]string
}

func fakeCompose(t *testing.T, fail string) *[]composeCall {
	t.Helper()
	var calls []composeCall
	previous := trustCompose
	trustCompose = func(_ context.Context, dir string, env []string, args ...string) ([]byte, error) {
		values := map[string]string{}
		for _, kv := range env {
			key, value, _ := strings.Cut(kv, "=")
			values[key] = value
		}
		calls = append(calls, composeCall{dir: dir, args: args, env: values})
		if fail != "" && composeHas(args, fail) {
			return []byte("compose exploded\n"), errors.New("exit status 1")
		}
		return nil, nil
	}
	previousWait := trustWaitForStub
	trustWaitForStub = func(context.Context, string, string) error { return nil }
	t.Cleanup(func() { trustCompose, trustWaitForStub = previous, previousWait })
	return &calls
}

func composeHas(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func newTrustEnvProject(t *testing.T, drivers string) string {
	t.Helper()
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "api/compose.yaml", "services: {}\n")
	enableTrust(t, root, "version: 1\nenabled: true\nenvironment:\n  compose: api/compose.yaml\n  ports: [TRUST_API_PORT]\n"+drivers)
	return root
}

func TestRunTrustEnvUpStartsAnIsolatedComposeProjectWithFreePorts(t *testing.T) {
	root := newTrustEnvProject(t, "")
	calls := fakeCompose(t, "")

	out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items")

	if err != nil {
		t.Fatalf("env up error = %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("compose calls = %v, want one up", *calls)
	}
	call := (*calls)[0]
	project := call.args[2]
	if !strings.HasPrefix(project, "gtrust-"+strings.ToLower(filepath.Base(root))+"-") || !strings.HasSuffix(project, "-items") {
		t.Fatalf("project = %q, want gtrust-<repo>-<hash>-items", project)
	}
	want := []string{"compose", "-p", project, "-f", filepath.Join(root, "api", "compose.yaml"), "up", "-d", "--wait", "--build"}
	if strings.Join(call.args, " ") != strings.Join(want, " ") {
		t.Fatalf("compose args = %q, want %q", call.args, want)
	}
	port, err := strconv.Atoi(call.env["TRUST_API_PORT"])
	if err != nil || port <= 0 {
		t.Fatalf("TRUST_API_PORT = %q, want a free port", call.env["TRUST_API_PORT"])
	}
	if want := "trust env: items up as " + project + "\n  TRUST_API_PORT=" + call.env["TRUST_API_PORT"] + "\n"; out != want {
		t.Fatalf("env up stdout = %q, want %q", out, want)
	}

	_, err = runTrustCapture("env", "up", "--cwd", root, "--feature", "items")
	if err == nil || !strings.Contains(err.Error(), "gentle-ai trust env down --cwd "+root+" --feature items") {
		t.Fatalf("second env up error = %v, want refusal naming env down", err)
	}
}

func TestRunTrustEnvUpCleansUpWhenComposeFails(t *testing.T) {
	root := newTrustEnvProject(t, "")
	calls := fakeCompose(t, "up")

	_, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items")

	if err == nil || !strings.Contains(err.Error(), "compose exploded") || !strings.Contains(err.Error(), "gentle-ai trust env up --cwd") {
		t.Fatalf("env up error = %v, want compose output and a rerun", err)
	}
	if len(*calls) != 2 || !composeHas((*calls)[1].args, "down") {
		t.Fatalf("compose calls = %v, want up then down", *calls)
	}
	if out, _ := runTrustCapture("env", "down", "--cwd", root, "--feature", "items"); out != "trust env: items is not up\n" {
		t.Fatalf("env down after failed up = %q, want not up", out)
	}
}

func TestRunTrustEnvDownRemovesTheProjectAndItsVolumes(t *testing.T) {
	root := newTrustEnvProject(t, "")
	calls := fakeCompose(t, "")
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("env", "down", "--cwd", root, "--feature", "items")

	if err != nil || out != "trust env: items down\n" {
		t.Fatalf("env down = %q, %v", out, err)
	}
	down := (*calls)[1].args
	if !composeHas(down, "down") || !composeHas(down, "-v") || !composeHas(down, "--remove-orphans") || !composeHas(down, (*calls)[0].args[2]) || !composeHas(down, filepath.Join(root, "api", "compose.yaml")) {
		t.Fatalf("down args = %q, want the same project removed with volumes and orphans", down)
	}
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatalf("env up after down error = %v, want a fresh start", err)
	}
}

func TestRunTrustEnvRefusesMissingEnvironmentAndBadFeature(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	fakeCompose(t, "")

	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err == nil || !strings.Contains(err.Error(), "environment.compose") {
		t.Fatalf("env up error = %v, want missing environment refusal", err)
	}
	for _, args := range [][]string{
		{"env", "up", "--cwd", root, "--feature", "Bad Name"},
		{"env", "up", "--cwd", root},
		{"env", "status", "--cwd", root, "--feature", "items"},
	} {
		if _, err := runTrustCapture(args...); err == nil || !strings.Contains(err.Error(), "gentle-ai trust") {
			t.Fatalf("RunTrust(%v) error = %v, want usage refusal", args, err)
		}
	}
}

func TestRunTrustRunDrivesTheFeatureEnvironment(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: health\n    kind: command\n    run: [sh, -c, 'echo \"port=$TRUST_API_PORT feature=$TRUST_FEATURE\"']\n")
	calls := fakeCompose(t, "")
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}
	port := (*calls)[0].env["TRUST_API_PORT"]

	out, err := runTrustCapture("run", "--cwd", root, "--feature", "items", "--json")

	if err != nil {
		t.Fatalf("run error = %v (stdout %q)", err, out)
	}
	var report struct {
		Schema  string `json:"schema"`
		Feature string `json:"feature"`
		Passed  bool   `json:"passed"`
		Results []struct {
			Name      string   `json:"name"`
			Passed    bool     `json:"passed"`
			Artifacts []string `json:"artifacts"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("run stdout = %q, want JSON: %v", out, err)
	}
	if report.Schema != "gentle-ai.trust-run/v1" || report.Feature != "items" || !report.Passed || len(report.Results) != 1 || !report.Results[0].Passed {
		t.Fatalf("report = %#v", report)
	}
	log, err := os.ReadFile(report.Results[0].Artifacts[0])
	if err != nil || string(log) != "port="+port+" feature=items\n" {
		t.Fatalf("driver log = %q, %v; want the environment's port", log, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(report.Results[0].Artifacts[0]), "report.json")); err != nil {
		t.Fatalf("report.json next to the artifacts: %v", err)
	}
}

func TestRunTrustRunFailsWhenADriverFails(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: ok\n    kind: command\n    run: [true]\n  - name: broken\n    kind: command\n    run: [sh, -c, 'exit 4']\n")
	fakeCompose(t, "")
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("run", "--cwd", root, "--feature", "items")

	if err == nil || !strings.Contains(err.Error(), "1 of 2 drivers failed") || !strings.Contains(err.Error(), "gentle-ai trust run --cwd") {
		t.Fatalf("run error = %v, want failure summary naming the rerun", err)
	}
	if !strings.Contains(out, "PASS ok (command)") || !strings.Contains(out, "FAIL broken (command): exit status 4") || !strings.Contains(out, "artifacts: ") {
		t.Fatalf("run stdout = %q", out)
	}
}

func TestRunTrustRunNeedsTheEnvironmentUpAndDrivers(t *testing.T) {
	root := newTrustEnvProject(t, "drivers:\n  - name: ok\n    kind: command\n    run: [true]\n")
	fakeCompose(t, "")
	if _, err := runTrustCapture("run", "--cwd", root, "--feature", "items"); err == nil || !strings.Contains(err.Error(), "gentle-ai trust env up --cwd "+root+" --feature items") {
		t.Fatalf("run error = %v, want refusal naming env up", err)
	}

	bare := newTrustGitRoot(t)
	enableTrust(t, bare, "version: 1\nenabled: true\n")
	if _, err := runTrustCapture("run", "--cwd", bare, "--feature", "items"); err == nil || !strings.Contains(err.Error(), "no drivers") {
		t.Fatalf("run error = %v, want refusal for a project without drivers", err)
	}
}

func TestTrustEnvProjectSeparatesReposWithTheSameFolderName(t *testing.T) {
	a := trustEnvProject("/work/one/app", "items")
	b := trustEnvProject("/work/two/app", "items")

	if a == b {
		t.Fatalf("project names collide: %q", a)
	}
	if a != trustEnvProject("/work/one/app", "items") {
		t.Fatal("project name is not stable for the same root")
	}
	if len(trustEnvProject("/w/"+strings.Repeat("x", 80), "a-very-long-feature-name-for-testing")) > 63 {
		t.Fatal("project name exceeds 63 characters")
	}
	if !strings.HasSuffix(trustEnvProject("/w/"+strings.Repeat("x", 80), "a-very-long-feature-name-for-testing"), "-a-very-long-feature-name-for-testing") {
		t.Fatal("a long repo name truncated the feature away")
	}
}

func TestRunTrustEnvUpRemovesTheProjectWhenItCannotRecordState(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := newTrustEnvProject(t, "")
	calls := fakeCompose(t, "")
	envDir := filepath.Join(root, ".git", "gentle-ai", "trust", "env")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(envDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(envDir, 0o755) })

	_, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items")

	if err == nil || !strings.Contains(err.Error(), "gentle-ai trust env up --cwd") {
		t.Fatalf("env up error = %v, want a state failure naming the rerun", err)
	}
	if len(*calls) != 2 || !composeHas((*calls)[1].args, "down") {
		t.Fatalf("compose calls = %v, want the started project removed", *calls)
	}
}

func TestRunTrustEnvDownWorksWhenTheComposeFileIsGone(t *testing.T) {
	root := newTrustEnvProject(t, "")
	calls := fakeCompose(t, "")
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "api", "compose.yaml")); err != nil {
		t.Fatal(err)
	}

	if _, err := runTrustCapture("env", "down", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}
	if composeHas((*calls)[1].args, "-f") || !strings.HasPrefix(filepath.Base((*calls)[1].dir), "gtrust-down-") {
		t.Fatalf("down = %q in %s, want the project removed by name outside the project, so no other compose file is loaded", (*calls)[1].args, (*calls)[1].dir)
	}
}

func TestRunTrustEnvUpGivesEachPortVariableADistinctPort(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "api/compose.yaml", "services: {}\n")
	enableTrust(t, root, "version: 1\nenabled: true\nenvironment:\n  compose: api/compose.yaml\n  ports: [A_PORT, B_PORT, C_PORT]\n")
	calls := fakeCompose(t, "")

	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatal(err)
	}
	env := (*calls)[0].env
	if env["A_PORT"] == env["B_PORT"] || env["B_PORT"] == env["C_PORT"] || env["A_PORT"] == env["C_PORT"] {
		t.Fatalf("ports = %v, want distinct values", env)
	}
}
