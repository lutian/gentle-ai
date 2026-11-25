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
	Version int  `yaml:"version"`
	Enabled bool `yaml:"enabled"`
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
	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, true, fmt.Errorf("parse %s: %w", ConfigRelPath, err)
	}
	if cfg.Version != CurrentVersion {
		return Config{}, true, fmt.Errorf("%s: unsupported version %d (want %d)", ConfigRelPath, cfg.Version, CurrentVersion)
	}
	return cfg, true, nil
}

// Init writes the default enabled configuration and refuses to replace an
// existing file. It returns the written path.
func Init(root string) (string, error) {
	path := ConfigPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(ConfigRelPath), err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("%w: %s", ErrConfigExists, path)
	}
	if err != nil {
		return "", fmt.Errorf("create %s: %w", ConfigRelPath, err)
	}
	if _, err := fmt.Fprintf(file, "version: %d\nenabled: true\n", CurrentVersion); err != nil {
		_ = file.Close()
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("write %s: %w", ConfigRelPath, err)
	}
	return path, nil
}
