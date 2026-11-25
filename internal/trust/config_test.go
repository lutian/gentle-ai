package trust

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadReportsDisabledWhenConfigIsAbsent(t *testing.T) {
	root := t.TempDir()

	cfg, found, err := Load(root)

	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if found {
		t.Fatal("Load() found = true, want false for a project without trust config")
	}
	if cfg.Enabled {
		t.Fatal("Load() Enabled = true, want opt-in default false")
	}
}

func TestInitWritesDefaultConfigThatLoadsEnabled(t *testing.T) {
	root := t.TempDir()

	path, err := Init(root)
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if want := filepath.Join(root, ".gentle-ai", "trust.yaml"); path != want {
		t.Fatalf("Init() path = %q, want %q", path, want)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if want := "version: 1\nenabled: true\n"; string(content) != want {
		t.Fatalf("config = %q, want %q", content, want)
	}

	cfg, found, err := Load(root)
	if err != nil || !found || !cfg.Enabled || cfg.Version != 1 {
		t.Fatalf("Load() = %+v, %v, %v; want enabled version 1 found", cfg, found, err)
	}
}

func TestInitRefusesToOverwriteExistingConfig(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".gentle-ai")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	original := []byte("version: 1\nenabled: false\n")
	path := filepath.Join(dir, "trust.yaml")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Init(root)

	if !errors.Is(err, ErrConfigExists) {
		t.Fatalf("Init() error = %v, want ErrConfigExists", err)
	}
	content, readErr := os.ReadFile(path)
	if readErr != nil || string(content) != string(original) {
		t.Fatalf("existing config changed: %q, %v", content, readErr)
	}
}

func TestLoadReportsFoundButDisabledConfig(t *testing.T) {
	root := t.TempDir()
	writeTrustConfig(t, root, "version: 1\nenabled: false\n")

	cfg, found, err := Load(root)

	if err != nil || !found || cfg.Enabled {
		t.Fatalf("Load() = %+v, %v, %v; want found and disabled", cfg, found, err)
	}
}

func TestLoadNamesMissingVersionDistinctly(t *testing.T) {
	for name, body := range map[string]string{
		"missing field": "enabled: true\n",
		"empty file":    "",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeTrustConfig(t, root, body)

			_, _, err := Load(root)

			if err == nil || !strings.Contains(err.Error(), "missing version") {
				t.Fatalf("Load() error = %v, want missing version", err)
			}
		})
	}
}

func TestInitLeavesNoTemporaryFiles(t *testing.T) {
	root := t.TempDir()

	if _, err := Init(root); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(filepath.Join(root, ".gentle-ai"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "trust.yaml" {
		t.Fatalf(".gentle-ai entries = %v, want only trust.yaml", entries)
	}
}

func writeTrustConfig(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, ".gentle-ai")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trust.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsUnknownFieldsAndUnsupportedVersion(t *testing.T) {
	for name, body := range map[string]string{
		"unknown field":       "version: 1\nenabled: true\nmerge: auto\n",
		"unsupported version": "version: 2\nenabled: true\n",
		"missing version":     "enabled: true\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, ".gentle-ai")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "trust.yaml"), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}

			_, _, err := Load(root)

			if err == nil || !strings.Contains(err.Error(), ".gentle-ai/trust.yaml") {
				t.Fatalf("Load() error = %v, want an error naming .gentle-ai/trust.yaml", err)
			}
		})
	}
}
