package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const angularTrust = "version: 1\nenabled: true\ndrivers:\n  - name: add-name\n    kind: command\n    run: [npx, playwright, test]\n    artifacts: [\"test-results/**/*.png\"]\n"

func useKitStore(t *testing.T) string {
	t.Helper()
	store := filepath.Join(t.TempDir(), "kits")
	t.Setenv("GENTLE_AI_TRUST_KITS", store)
	return store
}

func angularProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, angularTrust)
	writeProjectFile(t, root, "angular.json", "{}")
	writeProjectFile(t, root, "playwright.config.ts", "export default {}")
	writeProjectFile(t, root, "e2e/add-name.spec.ts", "test")
	writeProjectFile(t, root, "e2e/helpers/form.ts", "helper")
	return root
}

func runKit(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := RunTrust(append([]string{"kit"}, args...), &out)
	return out.String(), err
}

func saveAngularKit(t *testing.T, root string) {
	t.Helper()
	if out, err := runKit(t, "save", "angular", "--cwd", root, "--driver", "add-name", "--detect", "angular.json", "--file", "playwright.config.ts", "--file", "e2e/**/*.ts", "--requires", "node", "--setup", "npm install -D @playwright/test@1.64.1"); err != nil {
		t.Fatalf("kit save error = %v, output %s", err, out)
	}
}

func TestRunTrustKitSaveThenApplyReusesTheBaseInAnotherProject(t *testing.T) {
	store := useKitStore(t)
	saveAngularKit(t, angularProject(t))
	for _, rel := range []string{"kit.yaml", "files/playwright.config.ts", "files/e2e/add-name.spec.ts", "files/e2e/helpers/form.ts"} {
		if _, err := os.Stat(filepath.Join(store, "angular", filepath.FromSlash(rel))); err != nil {
			t.Fatalf("store is missing %s: %v", rel, err)
		}
	}

	other := newTrustGitRoot(t)
	writeProjectFile(t, other, "angular.json", "{}")
	writeProjectFile(t, other, "playwright.config.ts", "mine")
	out, err := runKit(t, "apply", "angular", "--cwd", other)
	if err != nil {
		t.Fatalf("kit apply error = %v, output %s", err, out)
	}
	for _, want := range []string{"added e2e/add-name.spec.ts", "added e2e/helpers/form.ts", "kept playwright.config.ts (the project already has it)", "setup: npm install -D @playwright/test@1.64.1", "- name: add-name", "kind: command", "test-results/**/*.png"} {
		if !strings.Contains(out, want) {
			t.Fatalf("apply output = %s, want %q", out, want)
		}
	}
	if content, _ := os.ReadFile(filepath.Join(other, "playwright.config.ts")); string(content) != "mine" {
		t.Fatalf("apply overwrote the project's file: %q", content)
	}
	if content, _ := os.ReadFile(filepath.Join(other, "e2e", "helpers", "form.ts")); string(content) != "helper" {
		t.Fatalf("copied file = %q", content)
	}
}

func TestRunTrustKitListMarksTheKitsThatFitTheProject(t *testing.T) {
	useKitStore(t)
	saveAngularKit(t, angularProject(t))
	react := newTrustGitRoot(t)
	writeProjectFile(t, react, "package.json", "{}")

	out, err := runKit(t, "list", "--cwd", react)
	if err != nil || !strings.Contains(out, "angular") || strings.Contains(out, "fits this project") {
		t.Fatalf("list on a react project = %q, %v", out, err)
	}
	out, err = runKit(t, "list", "--cwd", angularProject(t), "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Schema string `json:"schema"`
		Kits   []struct {
			Stack  string   `json:"stack"`
			Fits   bool     `json:"fits"`
			Detect []string `json:"detect"`
		} `json:"kits"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("json %q: %v", out, err)
	}
	if report.Schema != "gentle-ai.trust-kits/v1" || len(report.Kits) != 1 || !report.Kits[0].Fits || report.Kits[0].Detect[0] != "angular.json" {
		t.Fatalf("report = %#v", report)
	}
}

func TestRunTrustKitListWithAnEmptyStore(t *testing.T) {
	useKitStore(t)
	out, err := runKit(t, "list")
	if err != nil || !strings.Contains(out, "no stack kits yet") {
		t.Fatalf("list = %q, %v", out, err)
	}
}

func TestRunTrustKitShowPrintsTheKit(t *testing.T) {
	useKitStore(t)
	saveAngularKit(t, angularProject(t))

	out, err := runKit(t, "show", "angular")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stack: angular", "angular.json", "files:", "e2e/helpers/form.ts"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show = %s, want %q", out, want)
		}
	}
}

func TestRunTrustKitSaveRefusesToReplaceWithoutForce(t *testing.T) {
	store := useKitStore(t)
	root := angularProject(t)
	saveAngularKit(t, root)

	_, err := runKit(t, "save", "angular", "--cwd", root, "--driver", "add-name", "--detect", "angular.json", "--file", "e2e/add-name.spec.ts")
	if err == nil || !strings.Contains(err.Error(), "kit angular already exists") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("error = %v, want a refusal naming --force", err)
	}
	if _, err := os.Stat(filepath.Join(store, "angular", "files", "e2e", "helpers", "form.ts")); err != nil {
		t.Fatalf("the refused save changed the kit: %v", err)
	}
	if _, err := runKit(t, "save", "angular", "--cwd", root, "--driver", "add-name", "--detect", "angular.json", "--file", "e2e/add-name.spec.ts", "--force"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store, "angular", "files", "e2e", "helpers", "form.ts")); !os.IsNotExist(err) {
		t.Fatalf("--force must replace the whole kit: %v", err)
	}
}

func TestRunTrustKitRefusesBadInput(t *testing.T) {
	useKitStore(t)
	root := angularProject(t)
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"unknown driver":  {[]string{"save", "angular", "--cwd", root, "--driver", "nope", "--detect", "angular.json", "--file", "e2e/*.ts"}, `no driver "nope"`},
		"no detect":       {[]string{"save", "angular", "--cwd", root, "--driver", "add-name", "--file", "e2e/*.ts"}, "--detect"},
		"missing marker":  {[]string{"save", "angular", "--cwd", root, "--driver", "add-name", "--detect", "nx.json", "--file", "e2e/*.ts"}, "nx.json is not in the project"},
		"empty glob":      {[]string{"save", "angular", "--cwd", root, "--driver", "add-name", "--detect", "angular.json", "--file", "cypress/*.ts"}, "--file cypress/*.ts matched no file"},
		"bad stack name":  {[]string{"save", "Angular!", "--cwd", root, "--driver", "add-name", "--detect", "angular.json", "--file", "e2e/*.ts"}, "lowercase letters"},
		"escaping glob":   {[]string{"save", "angular", "--cwd", root, "--driver", "add-name", "--detect", "angular.json", "--file", "../x"}, "project-relative"},
		"unknown kit":     {[]string{"apply", "vue", "--cwd", root}, "no stack kit vue; list them with 'gentle-ai trust kit list'"},
		"unknown command": {[]string{"remove", "angular"}, "usage: gentle-ai trust kit"},
	} {
		if _, err := runKit(t, tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: error = %v, want %q", name, err, tc.want)
		}
	}
}

func TestRunTrustKitApplyWarnsWhenTheKitDoesNotFit(t *testing.T) {
	useKitStore(t)
	if _, err := runKit(t, "save", "angular", "--cwd", angularProject(t), "--driver", "add-name", "--detect", "angular.json", "--file", "e2e/*.ts", "--requires", "gtrust-no-such-program"); err != nil {
		t.Fatal(err)
	}
	other := newTrustGitRoot(t)

	out, err := runKit(t, "apply", "angular", "--cwd", other)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"warning: this project has no angular.json", "warning: missing on PATH: gtrust-no-such-program"} {
		if !strings.Contains(out, want) {
			t.Fatalf("apply = %s, want %q", out, want)
		}
	}
}

func TestRunTrustKitApplyNeverWritesThroughProjectSymlinks(t *testing.T) {
	useKitStore(t)
	saveAngularKit(t, angularProject(t))
	other := newTrustGitRoot(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(other, "e2e")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing.ts"), filepath.Join(other, "playwright.config.ts")); err != nil {
		t.Fatal(err)
	}

	out, err := runKit(t, "apply", "angular", "--cwd", other)
	if err != nil {
		t.Fatalf("apply error = %v, output %s", err, out)
	}
	for _, want := range []string{"skipped e2e/add-name.spec.ts (e2e is a symlink in the project)", "skipped e2e/helpers/form.ts (e2e is a symlink in the project)", "skipped playwright.config.ts (playwright.config.ts is a symlink in the project)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("apply = %s, want %q", out, want)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("apply wrote outside the project: %v", entries)
	}
}

func TestRunTrustKitListSkipsABrokenKitAndListsTheRest(t *testing.T) {
	store := useKitStore(t)
	saveAngularKit(t, angularProject(t))
	writeProjectFile(t, store, "broken/kit.yaml", "version: [\n")

	out, err := runKit(t, "list")
	if err != nil || !strings.Contains(out, "angular") || !strings.Contains(out, "warning: skipped kit broken:") {
		t.Fatalf("list = %q, %v; want angular listed and broken reported", out, err)
	}
	out, err = runKit(t, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Kits    []struct{ Stack string } `json:"kits"`
		Skipped []struct {
			Stack string `json:"stack"`
			Error string `json:"error"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Kits) != 1 || len(report.Skipped) != 1 || report.Skipped[0].Stack != "broken" || report.Skipped[0].Error == "" {
		t.Fatalf("report = %#v", report)
	}
}
