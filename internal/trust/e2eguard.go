package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// RuleE2ETestChanged reports an existing E2E test edited or deleted without a
// justification that names the spec requiring it. It is never baselined.
const RuleE2ETestChanged = "e2e-test-changed"

// TestChangesRelPath holds the justifications for E2E test changes.
const TestChangesRelPath = ".gentle-ai/test-changes.yaml"

// TestChanges lists why existing E2E tests changed. An entry justifies a
// change only when it is new in that change, so each edit needs its own.
type TestChanges struct {
	Version int          `yaml:"version"`
	Changes []TestChange `yaml:"changes"`
}

// TestChange justifies one E2E test edit or deletion.
type TestChange struct {
	Path   string `yaml:"path"`
	Spec   string `yaml:"spec"`
	Reason string `yaml:"reason"`
}

// FileChange is an E2E test that differs from the base revision.
type FileChange struct {
	Path    string
	Deleted bool
}

// E2EPatterns returns the globs of the project's E2E tests: e2e_tests plus
// every driver's flow file.
func (c Config) E2EPatterns() []string {
	patterns := append([]string{}, c.E2ETests...)
	for _, d := range c.Drivers {
		if d.Flow != "" {
			patterns = append(patterns, d.Flow)
		}
	}
	return patterns
}

// MatchesAnyGlob reports whether the project-relative file matches a glob.
func MatchesAnyGlob(file string, globs []string) bool {
	segments := strings.Split(file, "/")
	for _, glob := range globs {
		if globMatch(strings.Split(path.Clean(glob), "/"), segments) {
			return true
		}
	}
	return false
}

// ParseTestChanges reads the justifications file; empty content is no
// justifications.
func ParseTestChanges(content []byte) (TestChanges, error) {
	var changes TestChanges
	if len(bytes.TrimSpace(content)) == 0 {
		return changes, nil
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&changes); err != nil && !errors.Is(err, io.EOF) {
		return TestChanges{}, fmt.Errorf("parse %s: %w", TestChangesRelPath, err)
	}
	if changes.Version != 1 {
		return TestChanges{}, fmt.Errorf("%s: unsupported version %d (want version: 1)", TestChangesRelPath, changes.Version)
	}
	for i, change := range changes.Changes {
		if change.Path == "" || change.Spec == "" || strings.TrimSpace(change.Reason) == "" {
			return TestChanges{}, fmt.Errorf("%s: change #%d needs path, spec (file#S<n>) and reason", TestChangesRelPath, i+1)
		}
	}
	return changes, nil
}

// CheckE2EChanges reports each changed E2E test that has no new
// justification, or whose justification names a spec that does not exist.
func CheckE2EChanges(root string, changed []FileChange, base, current TestChanges) []Violation {
	var violations []Violation
	for _, change := range changed {
		verb := "edited"
		if change.Deleted {
			verb = "deleted"
		}
		var entry *TestChange
		for i := range current.Changes {
			candidate := current.Changes[i]
			if path.Clean(candidate.Path) != change.Path || containsChange(base.Changes, candidate) {
				continue
			}
			entry = &current.Changes[i]
			break
		}
		switch {
		case entry == nil:
			violations = append(violations, Violation{Path: change.Path, Rule: RuleE2ETestChanged, Message: fmt.Sprintf("existing E2E test %s without a justification; add it to %s with the S# that requires the change", verb, TestChangesRelPath)})
		case !specExists(root, entry.Spec):
			violations = append(violations, Violation{Path: change.Path, Rule: RuleE2ETestChanged, Message: fmt.Sprintf("the justification names %s, which does not exist; name an existing file#S<n>", entry.Spec)})
		}
	}
	return violations
}

func containsChange(changes []TestChange, want TestChange) bool {
	for _, change := range changes {
		if reflect.DeepEqual(change, want) {
			return true
		}
	}
	return false
}
