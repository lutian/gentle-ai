package trust

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func artifactSpec(script string, globs ...string) DriverSpec {
	return DriverSpec{Name: "flow", Kind: DriverCommand, Run: []string{"sh", "-c", script}, Artifacts: globs}
}

func TestCommandDriverCollectsTheEvidenceTheTestWrites(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "out")
	spec := artifactSpec("mkdir -p shots/sub && printf png > shots/a.png && printf webm > shots/sub/b.webm && printf no > shots/c.txt", "shots/**/*.png", "shots/**/*.webm")

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Spec: spec})

	if !result.Passed {
		t.Fatalf("result = %#v", result)
	}
	for _, rel := range []string{"shots/a.png", "shots/sub/b.webm"} {
		copied := filepath.Join(out, "flow-artifacts", filepath.FromSlash(rel))
		if !containsArtifact(result.Artifacts, copied) {
			t.Fatalf("artifacts = %q, want %s", result.Artifacts, copied)
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("the project file %s must stay in place: %v", rel, err)
		}
	}
	if containsArtifact(result.Artifacts, filepath.Join(out, "flow-artifacts", "shots", "c.txt")) {
		t.Fatalf("artifacts = %q, collected a file no glob names", result.Artifacts)
	}
}

func TestCommandDriverCollectsEvidenceWhenTheTestFails(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "out")

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Spec: artifactSpec("printf png > fail.png; exit 1", "*.png")})

	if result.Passed || !containsArtifact(result.Artifacts, filepath.Join(out, "flow-artifacts", "fail.png")) {
		t.Fatalf("result = %#v, want a failure that keeps its screenshot", result)
	}
}

func TestCommandDriverSkipsStaleFilesAndLogsEmptyGlobs(t *testing.T) {
	root := t.TempDir()
	stale := filepath.Join(root, "old.png")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "out")

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Spec: artifactSpec("true", "*.png", "videos/*.mp4")})

	if !result.Passed || containsArtifact(result.Artifacts, filepath.Join(out, "flow-artifacts", "old.png")) {
		t.Fatalf("result = %#v, want the stale screenshot left out", result)
	}
	log, _ := os.ReadFile(filepath.Join(out, "flow.log"))
	for _, want := range []string{"artifacts: no new file matched *.png", "artifacts: no new file matched videos/*.mp4"} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("log = %s, want %q", log, want)
		}
	}
}

func TestParseConfigValidatesArtifacts(t *testing.T) {
	ok := "version: 1\nenabled: true\ndrivers:\n  - name: a\n    kind: command\n    run: [x]\n    artifacts: [\"build/**/*.png\"]\n"
	if _, err := ParseConfig([]byte(ok)); err != nil {
		t.Fatalf("ParseConfig error = %v", err)
	}
	for body, want := range map[string]string{
		"drivers:\n  - name: a\n    kind: http\n    flow: f.yaml\n    artifacts: [a.png]\n":   "http drivers do not use artifacts",
		"drivers:\n  - name: a\n    kind: command\n    run: [x]\n    artifacts: [../a.png]\n": "artifacts must be project-relative",
		"drivers:\n  - name: a\n    kind: command\n    run: [x]\n    artifacts: [\"[\"]\n":    "invalid artifacts pattern",
	} {
		if _, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("ParseConfig(%q) error = %v, want %q", body, err, want)
		}
	}
}
