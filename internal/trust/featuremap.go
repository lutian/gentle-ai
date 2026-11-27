package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// RuleFeatureMapStale reports a feature map that no longer matches the code.
// It is never baselined: the agent keeps the map current with the change.
const RuleFeatureMapStale = "feature-map-stale"

const featureMapFix = "fix it following the trust-feature-map skill"

// FeatureMap says where each feature lives, what it is for and how it is used.
// Expected behavior comes from the specs it links, never from the map.
type FeatureMap struct {
	Version int `yaml:"version"`
	// Roots are the project folders whose files must belong to a feature.
	Roots    []string        `yaml:"roots"`
	Ignore   []string        `yaml:"ignore,omitempty"`
	Features []MappedFeature `yaml:"features"`
}

// MappedFeature is one entry of the feature map.
type MappedFeature struct {
	Name    string   `yaml:"name"`
	Summary string   `yaml:"summary"`
	Where   string   `yaml:"where"`
	Usage   string   `yaml:"usage"`
	Paths   []string `yaml:"paths"`
	Specs   []string `yaml:"specs,omitempty"`
	Drivers []string `yaml:"drivers,omitempty"`
}

func loadFeatureMap(file, rel string) (FeatureMap, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return FeatureMap{}, err
	}
	var m FeatureMap
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return FeatureMap{}, fmt.Errorf("trust: parse %s: %w; %s", rel, err, featureMapFix)
	}
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("trust: %s: %s; %s", rel, fmt.Sprintf(format, args...), featureMapFix)
	}
	if m.Version != 1 {
		return FeatureMap{}, invalid("unsupported version %d (want version: 1)", m.Version)
	}
	if len(m.Roots) == 0 {
		return FeatureMap{}, invalid("the map needs roots (the folders whose files must belong to a feature)")
	}
	for _, glob := range append(append([]string{}, m.Roots...), m.Ignore...) {
		if err := validRelGlob(glob); err != nil {
			return FeatureMap{}, invalid("roots and ignore %v", err)
		}
	}
	seen := map[string]bool{}
	for _, f := range m.Features {
		if f.Name == "" {
			return FeatureMap{}, invalid("every feature needs a name")
		}
		if seen[f.Name] {
			return FeatureMap{}, invalid("feature %s is listed twice", f.Name)
		}
		seen[f.Name] = true
		for field, value := range map[string]string{"summary": f.Summary, "where": f.Where, "usage": f.Usage} {
			if strings.TrimSpace(value) == "" {
				return FeatureMap{}, invalid("feature %s needs %s", f.Name, field)
			}
		}
		if len(f.Paths) == 0 {
			return FeatureMap{}, invalid("feature %s needs paths", f.Name)
		}
		for _, glob := range f.Paths {
			if err := validRelGlob(glob); err != nil {
				return FeatureMap{}, invalid("feature %s paths %v", f.Name, err)
			}
		}
	}
	return m, nil
}

// CheckFeatureMap reports where the configured feature map no longer matches
// the project: a path that matches no file, a spec or driver that does not
// exist, or a file under the roots that no feature covers. files are the
// project-relative files the check sees.
func CheckFeatureMap(root string, cfg Config, files []string) ([]Violation, error) {
	if cfg.FeatureMap == "" {
		return nil, nil
	}
	rel := path.Clean(cfg.FeatureMap)
	m, err := loadFeatureMap(filepath.Join(root, filepath.FromSlash(rel)), rel)
	if errors.Is(err, fs.ErrNotExist) {
		return []Violation{{Path: rel, Rule: RuleFeatureMapStale, Message: "the feature map is missing; " + featureMapFix}}, nil
	}
	if err != nil {
		return nil, err
	}
	var violations []Violation
	stale := func(format string, args ...any) {
		violations = append(violations, Violation{Path: rel, Rule: RuleFeatureMapStale, Message: fmt.Sprintf(format, args...)})
	}
	split := func(glob string) []string { return strings.Split(path.Clean(glob), "/") }
	matchesAny := func(file string, globs []string) bool {
		segments := strings.Split(file, "/")
		for _, glob := range globs {
			if globMatch(split(glob), segments) || globMatch(append(split(glob), "**"), segments) {
				return true
			}
		}
		return false
	}
	drivers := map[string]bool{}
	for _, d := range cfg.Drivers {
		drivers[d.Name] = true
	}
	sorted := append([]string{}, files...)
	sort.Strings(sorted)
	var covered []string
	for _, f := range m.Features {
		covered = append(covered, f.Paths...)
		for _, glob := range f.Paths {
			found := false
			for _, file := range sorted {
				if matchesAny(file, []string{glob}) {
					found = true
					break
				}
			}
			if !found {
				stale("feature %s: path %s matches no file", f.Name, glob)
			}
		}
		for _, ref := range f.Specs {
			if !specExists(root, ref) {
				stale("feature %s: spec %s not found", f.Name, ref)
			}
		}
		for _, name := range f.Drivers {
			if !drivers[name] {
				stale("feature %s: driver %s is not in %s", f.Name, name, ConfigRelPath)
			}
		}
	}
	for _, file := range sorted {
		if file == rel || !matchesAny(file, m.Roots) || matchesAny(file, m.Ignore) {
			continue
		}
		if !matchesAny(file, covered) {
			violations = append(violations, Violation{Path: file, Rule: RuleFeatureMapStale, Message: fmt.Sprintf("no feature in %s covers this file; add it to a feature's paths or to ignore", rel)})
		}
	}
	return violations, nil
}

// specExists reports whether ref (file.md#S3) names a file that lists that
// spec as a "- S3" item or a heading.
func specExists(root, ref string) bool {
	file, id, ok := strings.Cut(ref, "#")
	if !ok || id == "" || validRelGlob(file) != nil {
		return false
	}
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if err != nil {
		return false
	}
	pattern := regexp.MustCompile(`(?m)^\s*(?:[-*]|#+)\s*` + regexp.QuoteMeta(id) + `\b`)
	return pattern.Match(content)
}
