// Package trust owns the opt-in agent trust layer: per-project configuration
// for guardrails, verification drivers, evidence, and agent evals.
package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ConfigRelPath is the project-relative location of the trust configuration.
const ConfigRelPath = ".gentle-ai/trust.yaml"

// CurrentVersion is the only configuration schema version this build reads.
const CurrentVersion = 1

// ErrConfigExists reports that Init found a configuration it must not replace.
var ErrConfigExists = errors.New("trust config already exists")

// Config is the per-project trust configuration. A project without the file
// is disabled: the layer is strictly opt-in.
type Config struct {
	Version     int          `yaml:"version"`
	Enabled     bool         `yaml:"enabled"`
	Guardrails  Guardrails   `yaml:"guardrails,omitempty"`
	Environment Environment  `yaml:"environment,omitempty"`
	Drivers     []DriverSpec `yaml:"drivers,omitempty"`
	// FeatureMap is the project-relative feature map that trust check keeps
	// current; empty leaves the map unchecked.
	FeatureMap string `yaml:"feature_map,omitempty"`
	// E2ETests are globs of E2E tests besides the driver flows; editing or
	// deleting one needs a justification in .gentle-ai/test-changes.yaml.
	E2ETests []string `yaml:"e2e_tests,omitempty"`
	// SkillEvals give each skill the task its eval runs; a changed SKILL.md
	// needs a passing eval of its current content.
	SkillEvals []SkillEval `yaml:"skill_evals,omitempty"`
}

// ConfigPath returns the absolute configuration path for a project root.
func ConfigPath(root string) string {
	return filepath.Join(root, filepath.FromSlash(ConfigRelPath))
}

// Load reads the project configuration. found is false, with a disabled
// zero Config, when the project has no configuration file.
func Load(root string) (Config, bool, error) {
	content, err := os.ReadFile(ConfigPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, fmt.Errorf("read %s: %w", ConfigRelPath, err)
	}
	cfg, err := ParseConfig(content)
	return cfg, true, err
}

// ParseConfig decodes and validates configuration bytes, such as the file's
// content at a base revision.
func ParseConfig(content []byte) (Config, error) {
	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse %s: %w", ConfigRelPath, err)
	}
	if cfg.Version == 0 {
		return Config{}, fmt.Errorf("%s: missing version (want version: %d)", ConfigRelPath, CurrentVersion)
	}
	if cfg.Version != CurrentVersion {
		return Config{}, fmt.Errorf("%s: unsupported version %d (want %d)", ConfigRelPath, cfg.Version, CurrentVersion)
	}
	if err := cfg.Guardrails.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := cfg.Environment.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := validateDrivers(cfg.Drivers); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := validateDriverScenarios(cfg.Drivers, cfg.Environment.Dependencies); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	if err := validateSkillEvals(cfg.SkillEvals); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigRelPath, err)
	}
	for _, glob := range cfg.E2ETests {
		if err := validRelGlob(glob); err != nil {
			return Config{}, fmt.Errorf("%s: e2e_tests %v", ConfigRelPath, err)
		}
	}
	if cfg.FeatureMap != "" && validRelGlob(cfg.FeatureMap) != nil {
		return Config{}, fmt.Errorf("%s: feature_map must be project-relative, got %q", ConfigRelPath, cfg.FeatureMap)
	}
	return cfg, nil
}

// Init writes the default enabled configuration and refuses to replace an
// existing file. The content is written to a temporary sibling and linked into
// place, so a failed write never leaves a partial configuration behind.
func Init(root string) (string, error) {
	path := ConfigPath(root)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(ConfigRelPath), err)
	}
	tmp, err := os.CreateTemp(dir, ".trust-*.yaml")
	if err != nil {
		return "", fmt.Errorf("create %s: %w", ConfigRelPath, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := fmt.Fprintf(tmp, "version: %d\nenabled: true\n", CurrentVersion); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%w: %s", ErrConfigExists, path)
		}
		return "", fmt.Errorf("create %s: %w", ConfigRelPath, err)
	}
	return path, nil
}
