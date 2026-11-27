package trust

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakePlaywright struct {
	fail     bool
	calls    []string
	dirs     []string
	envs     [][]string
	wrappers []string
	results  string
}

func (f *fakePlaywright) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	f.dirs = append(f.dirs, dir)
	f.envs = append(f.envs, env)
	for i, arg := range args {
		if arg == "--config" {
			content, err := os.ReadFile(filepath.Join(dir, args[i+1]))
			if err != nil {
				return nil, err
			}
			f.wrappers = append(f.wrappers, string(content))
		}
	}
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, "PLAYWRIGHT_JUNIT_OUTPUT_NAME="); ok {
			_ = os.WriteFile(value, []byte("<testsuites/>"), 0o644)
		}
	}
	test := filepath.Join(f.results, "add-name-adds-at-the-end")
	_ = os.MkdirAll(test, 0o755)
	_ = os.WriteFile(filepath.Join(test, "video.webm"), []byte("webm"), 0o644)
	_ = os.WriteFile(filepath.Join(test, "test-finished-1.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(test, "trace.zip"), []byte("zip"), 0o644)
	if f.fail {
		return []byte("1 failed\n"), errors.New("exit status 1")
	}
	return []byte("1 passed\n"), nil
}

func (f *fakePlaywright) Start(context.Context, string, []string, string, ...string) (func() error, <-chan struct{}, error) {
	return nil, nil, errors.New("not used")
}

func playwrightProject(t *testing.T, config string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"web/package.json": `{"devDependencies":{"@playwright/test":"1.0.0"}}`,
		"web/node_modules/@playwright/test/package.json": `{}`,
		"web/e2e/add-name.spec.ts":                       "test",
	}
	if config != "" {
		files["web/"+config] = "export default {}"
	}
	for rel, content := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func usePlaywright(t *testing.T, f *fakePlaywright) {
	t.Helper()
	previous := playwrightTools
	playwrightTools = f
	t.Cleanup(func() { playwrightTools = previous })
}

func playwrightSpec() DriverSpec {
	return DriverSpec{Name: "add-name", Kind: DriverPlaywright, App: "web", Flow: "web/e2e/add-name.spec.ts"}
}

func TestPlaywrightDriverRecordsVideoScreenshotsAndTrace(t *testing.T) {
	root := playwrightProject(t, "playwright.config.ts")
	out := filepath.Join(root, "out")
	fake := &fakePlaywright{results: filepath.Join(out, "add-name-results")}
	usePlaywright(t, fake)

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Env: map[string]string{"TRUST_WEB_PORT": "18080"}, Spec: playwrightSpec()})

	if !result.Passed {
		t.Fatalf("result = %#v, want pass", result)
	}
	if len(fake.calls) != 1 || !strings.HasPrefix(fake.calls[0], "npx --no-install playwright test e2e/add-name.spec.ts --config .gtrust-add-name.playwright.config.ts --reporter=line,junit") {
		t.Fatalf("calls = %q", fake.calls)
	}
	if fake.dirs[0] != filepath.Join(root, "web") {
		t.Fatalf("dir = %s, want the app folder", fake.dirs[0])
	}
	env := strings.Join(fake.envs[0], " ")
	for _, want := range []string{"TRUST_WEB_PORT=18080", "PLAYWRIGHT_JUNIT_OUTPUT_NAME=" + filepath.Join(out, "add-name-junit.xml")} {
		if !strings.Contains(env, want) {
			t.Fatalf("env = %q, want %q", env, want)
		}
	}
	wrapper := fake.wrappers[0]
	for _, want := range []string{`import base from "./playwright.config"`, `video: "on"`, `screenshot: "on"`, `trace: "on"`, `outputDir: "` + filepath.ToSlash(filepath.Join(out, "add-name-results")) + `"`} {
		if !strings.Contains(wrapper, want) {
			t.Fatalf("wrapper = %s, want %q", wrapper, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "web", ".gtrust-add-name.playwright.config.ts")); !os.IsNotExist(err) {
		t.Fatalf("wrapper config left in the app folder: %v", err)
	}
	for _, name := range []string{"add-name.log", "add-name-junit.xml", "add-name-results/add-name-adds-at-the-end/video.webm", "add-name-results/add-name-adds-at-the-end/test-finished-1.png", "add-name-results/add-name-adds-at-the-end/trace.zip"} {
		if !containsArtifact(result.Artifacts, filepath.Join(out, filepath.FromSlash(name))) {
			t.Fatalf("artifacts = %q, want %s", result.Artifacts, name)
		}
	}
}

func TestPlaywrightDriverWorksWithoutAProjectConfig(t *testing.T) {
	root := playwrightProject(t, "")
	fake := &fakePlaywright{results: filepath.Join(root, "out", "add-name-results")}
	usePlaywright(t, fake)

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: playwrightSpec()})

	if !result.Passed || strings.Contains(fake.wrappers[0], "import base") || !strings.Contains(fake.wrappers[0], `testDir: "."`) {
		t.Fatalf("result = %#v, wrapper = %s; want a standalone config", result, fake.wrappers[0])
	}
}

func TestPlaywrightDriverFailsWhenTheTestFailsButKeepsTheVideo(t *testing.T) {
	root := playwrightProject(t, "playwright.config.ts")
	out := filepath.Join(root, "out")
	usePlaywright(t, &fakePlaywright{fail: true, results: filepath.Join(out, "add-name-results")})

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Spec: playwrightSpec()})

	if result.Passed || !strings.Contains(result.Detail, "playwright test e2e/add-name.spec.ts failed") {
		t.Fatalf("result = %#v, want a test failure", result)
	}
	if !containsArtifact(result.Artifacts, filepath.Join(out, "add-name-results", "add-name-adds-at-the-end", "video.webm")) {
		t.Fatalf("artifacts = %q, want the video of the failing test", result.Artifacts)
	}
}

func TestPlaywrightDriverNeedsTheProjectDependencies(t *testing.T) {
	root := playwrightProject(t, "playwright.config.ts")
	if err := os.RemoveAll(filepath.Join(root, "web", "node_modules")); err != nil {
		t.Fatal(err)
	}
	fake := &fakePlaywright{}
	usePlaywright(t, fake)

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: playwrightSpec()})

	if result.Passed || !strings.Contains(result.Detail, "@playwright/test is not installed in web") || len(fake.calls) != 0 {
		t.Fatalf("result = %#v calls = %q, want a missing dependency failure before running", result, fake.calls)
	}
}
