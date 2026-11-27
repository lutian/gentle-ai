package trust

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodMap = `version: 1
roots: [site]
ignore: ["site/vendor/**"]
features:
  - name: add-name
    summary: Adds a name to the list
    where: Home page -> Name field -> Add
    usage: Type a name and press Add; it appears at the end of the list
    paths: [site/app.js, site/index.html]
    specs: ["odd/tasks/web.md#S1"]
    drivers: [add-name]
  - name: assets
    summary: Static assets
    where: Served under /assets
    usage: Referenced by the pages
    paths: [site/assets]
`

func featureMapProject(t *testing.T, mapBody string, extra map[string]string) (string, Config, []string) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		".gentle-ai/feature-map.yaml": mapBody,
		"site/app.js":                 "app",
		"site/index.html":             "html",
		"site/vendor/lib.js":          "lib",
		"odd/tasks/web.md":            "## Specs\n- S1 — Adding a name appends it.\n",
		"README.md":                   "readme",
		"site/assets/logo.svg":        "svg",
	}
	for rel, body := range extra {
		files[rel] = body
	}
	var list []string
	for rel, body := range files {
		if body == "" {
			continue
		}
		list = append(list, rel)
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Config{Version: 1, Enabled: true, FeatureMap: ".gentle-ai/feature-map.yaml", Drivers: []DriverSpec{{Name: "add-name", Kind: DriverCommand, Run: []string{"true"}}}}
	return root, cfg, list
}

func messages(violations []Violation) string {
	var lines []string
	for _, v := range violations {
		lines = append(lines, v.Rule+" "+v.Path+": "+v.Message)
	}
	return strings.Join(lines, "\n")
}

func TestFeatureMapThatMatchesTheCodeIsFresh(t *testing.T) {
	root, cfg, files := featureMapProject(t, goodMap, nil)

	violations, err := CheckFeatureMap(root, cfg, files)

	if err != nil || len(violations) != 0 {
		t.Fatalf("violations = %s, err = %v; want a fresh map", messages(violations), err)
	}
}

func TestFeatureMapIsStaleWhenItNoLongerMatchesTheCode(t *testing.T) {
	stale := strings.NewReplacer("site/index.html]", "site/index.html, site/gone.js]", "#S1", "#S7", "drivers: [add-name]", "drivers: [add-name, checkout]").Replace(goodMap)
	root, cfg, files := featureMapProject(t, stale, map[string]string{"site/new.js": "new"})

	violations, err := CheckFeatureMap(root, cfg, files)
	if err != nil {
		t.Fatal(err)
	}

	got := messages(violations)
	for _, want := range []string{
		"feature-map-stale .gentle-ai/feature-map.yaml: feature add-name: path site/gone.js matches no file",
		"feature-map-stale .gentle-ai/feature-map.yaml: feature add-name: spec odd/tasks/web.md#S7 not found",
		"feature-map-stale .gentle-ai/feature-map.yaml: feature add-name: driver checkout is not in .gentle-ai/trust.yaml",
		"feature-map-stale site/new.js: no feature in .gentle-ai/feature-map.yaml covers this file; add it to a feature's paths or to ignore",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("violations =\n%s\nwant %q", got, want)
		}
	}
	if strings.Contains(got, "vendor") || strings.Contains(got, "README") {
		t.Fatalf("violations =\n%s\nwant ignored files and files outside roots left alone", got)
	}
}

func TestFeatureMapMissingFileIsStale(t *testing.T) {
	root, cfg, files := featureMapProject(t, goodMap, nil)
	if err := os.Remove(filepath.Join(root, ".gentle-ai", "feature-map.yaml")); err != nil {
		t.Fatal(err)
	}

	violations, err := CheckFeatureMap(root, cfg, files[:0])

	if err != nil || !strings.Contains(messages(violations), "feature-map-stale .gentle-ai/feature-map.yaml: the feature map is missing") {
		t.Fatalf("violations = %s, err = %v", messages(violations), err)
	}
}

func TestFeatureMapWithoutConfigIsNotChecked(t *testing.T) {
	root, cfg, files := featureMapProject(t, goodMap, map[string]string{"site/new.js": "new"})
	cfg.FeatureMap = ""

	if violations, err := CheckFeatureMap(root, cfg, files); err != nil || len(violations) != 0 {
		t.Fatalf("violations = %s, err = %v; want no check without feature_map", messages(violations), err)
	}
}

func TestFeatureMapRejectsAnInvalidMap(t *testing.T) {
	for body, want := range map[string]string{
		"version: 1\nfeatures: []\n": "needs roots",
		"version: 1\nroots: [site]\nfeatures:\n  - name: a\n    summary: s\n    where: w\n    usage: u\n":                                                                                      "feature a needs paths",
		"version: 1\nroots: [site]\nfeatures:\n  - name: a\n    summary: s\n    usage: u\n    paths: [site/app.js]\n":                                                                          "feature a needs where",
		"version: 1\nroots: [site]\nfeatures:\n  - {name: a, summary: s, where: w, usage: u, paths: [site/app.js]}\n  - {name: a, summary: s, where: w, usage: u, paths: [site/index.html]}\n": "feature a is listed twice",
		"version: 1\nroots: [../site]\nfeatures: []\n":        "project-relative",
		"version: 1\nroots: [site]\nfeatures: []\nextra: 1\n": "extra",
	} {
		root, cfg, files := featureMapProject(t, body, nil)
		_, err := CheckFeatureMap(root, cfg, files)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "trust-feature-map") {
			t.Fatalf("map %q: err = %v, want %q and the skill to fix it", body, err, want)
		}
	}
}

func TestConfigWeakeningCountsARemovedOrMovedFeatureMap(t *testing.T) {
	base := Config{Enabled: true, FeatureMap: ".gentle-ai/feature-map.yaml"}
	for current, want := range map[string]string{
		"":                              "feature map .gentle-ai/feature-map.yaml removed",
		"docs/feature-map.yaml":         "feature map changed from .gentle-ai/feature-map.yaml to docs/feature-map.yaml",
		"./.gentle-ai/feature-map.yaml": "",
	} {
		got := messages(ConfigWeakening(base, Config{Enabled: true, FeatureMap: current}))
		if (want == "" && got != "") || (want != "" && !strings.Contains(got, want)) {
			t.Fatalf("feature_map %q: weakening = %q, want %q", current, got, want)
		}
	}
}

func TestParseConfigValidatesFeatureMap(t *testing.T) {
	if _, err := ParseConfig([]byte("version: 1\nenabled: true\nfeature_map: .gentle-ai/feature-map.yaml\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig([]byte("version: 1\nenabled: true\nfeature_map: ../map.yaml\n")); err == nil || !strings.Contains(err.Error(), "feature_map must be project-relative") {
		t.Fatalf("err = %v", err)
	}
}
