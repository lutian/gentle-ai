package trust

import (
	"bufio"
	"bytes"
	"fmt"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// BaselineRelPath is the project-relative location of the guardrail baseline.
const BaselineRelPath = ".gentle-ai/guardrails-baseline.txt"

// Meta rules that protect the guardrails themselves. They cannot be disabled.
const (
	RuleBaselineGrowth     = "baseline-growth"
	RuleGuardrailsWeakened = "guardrails-weakened"
)

const baselineHeader = "# gentle-ai guardrails baseline v1: existing violations only; it may only shrink"

// BaselineKey identifies baselined violations without line numbers, so
// unrelated edits that move code never churn the baseline.
type BaselineKey struct {
	Path string
	Rule string
}

// Baseline maps each key to the number of violations it tolerates.
type Baseline map[BaselineKey]int

// BaselineFrom counts violations per file and rule.
func BaselineFrom(violations []Violation) Baseline {
	b := Baseline{}
	for _, violation := range violations {
		b[BaselineKey{Path: violation.Path, Rule: violation.Rule}]++
	}
	return b
}

func (b Baseline) sortedKeys() []BaselineKey {
	keys := make([]BaselineKey, 0, len(b))
	for key := range b {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Path != keys[j].Path {
			return keys[i].Path < keys[j].Path
		}
		return keys[i].Rule < keys[j].Rule
	})
	return keys
}

// Format renders the baseline as sorted, tab-separated lines.
func (b Baseline) Format() []byte {
	var buf bytes.Buffer
	buf.WriteString(baselineHeader + "\n")
	for _, key := range b.sortedKeys() {
		fmt.Fprintf(&buf, "%s\t%s\t%d\n", key.Path, key.Rule, b[key])
	}
	return buf.Bytes()
}

// ParseBaseline reads a baseline produced by Format.
func ParseBaseline(data []byte) (Baseline, error) {
	b := Baseline{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			return nil, fmt.Errorf("%s:%d: want <path>\\t<rule>\\t<count>", BaselineRelPath, lineNo)
		}
		count, err := strconv.Atoi(fields[2])
		if err != nil || count < 1 {
			return nil, fmt.Errorf("%s:%d: count %q must be a positive integer", BaselineRelPath, lineNo, fields[2])
		}
		if !isBuiltinRule(fields[1]) && !strings.HasPrefix(fields[1], "custom-") {
			return nil, fmt.Errorf("%s:%d: unknown rule %q", BaselineRelPath, lineNo, fields[1])
		}
		key := BaselineKey{Path: fields[0], Rule: fields[1]}
		if _, dup := b[key]; dup {
			return nil, fmt.Errorf("%s:%d: duplicate entry for %s %s", BaselineRelPath, lineNo, key.Path, key.Rule)
		}
		b[key] = count
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", BaselineRelPath, err)
	}
	return b, nil
}

// BaselineResult splits current violations into the ones that block and the
// ones the baseline still tolerates.
type BaselineResult struct {
	Blocking    []Violation
	Baselined   int
	Tightenable int
}

// ApplyBaseline blocks every violation of a key whose current count exceeds
// its baselined count; the baseline cannot tell old lines from new ones.
func ApplyBaseline(violations []Violation, b Baseline) BaselineResult {
	current := BaselineFrom(violations)
	var result BaselineResult
	for _, violation := range violations {
		key := BaselineKey{Path: violation.Path, Rule: violation.Rule}
		if current[key] > b[key] {
			result.Blocking = append(result.Blocking, violation)
		} else {
			result.Baselined++
		}
	}
	for key, allowed := range b {
		if current[key] < allowed {
			result.Tightenable += allowed - current[key]
		}
	}
	return result
}

// Tighten lowers each entry to its current count and drops fixed entries. It
// never adds an entry or raises a count.
func Tighten(old Baseline, violations []Violation) Baseline {
	current := BaselineFrom(violations)
	tightened := Baseline{}
	for key, allowed := range old {
		if count := min(allowed, current[key]); count > 0 {
			tightened[key] = count
		}
	}
	return tightened
}

// BaselineGrowth reports every entry the current baseline adds or raises
// relative to the base revision.
func BaselineGrowth(base, current Baseline) []Violation {
	var growth []Violation
	for _, key := range current.sortedKeys() {
		was, existed := base[key]
		now := current[key]
		switch {
		case !existed:
			growth = append(growth, growthViolation(fmt.Sprintf("%s %s added with %d", key.Path, key.Rule, now)))
		case now > was:
			growth = append(growth, growthViolation(fmt.Sprintf("%s %s grew from %d to %d", key.Path, key.Rule, was, now)))
		}
	}
	return growth
}

func growthViolation(detail string) Violation {
	return Violation{Path: BaselineRelPath, Rule: RuleBaselineGrowth, Message: "the baseline may only shrink: " + detail}
}

// ConfigWeakening reports every way the current configuration relaxes the
// guardrails relative to the base revision.
func ConfigWeakening(base, current Config) []Violation {
	var weakened []string
	if base.Enabled && !current.Enabled {
		weakened = append(weakened, "trust layer disabled (enabled: false)")
	}
	for _, rule := range current.Guardrails.Disable {
		if !contains(base.Guardrails.Disable, rule) {
			weakened = append(weakened, fmt.Sprintf("rule %s disabled", rule))
		}
	}
	for _, root := range base.Guardrails.FeatureRoots {
		if !containsCleanPath(current.Guardrails.FeatureRoots, root) {
			weakened = append(weakened, fmt.Sprintf("feature root %s removed", root))
		}
	}
	for _, rule := range base.Guardrails.Custom {
		match, found := findCustomRule(current.Guardrails.Custom, rule.ID)
		switch {
		case !found:
			weakened = append(weakened, fmt.Sprintf("custom rule %s removed", rule.ID))
		case !reflect.DeepEqual(match, rule):
			weakened = append(weakened, fmt.Sprintf("custom rule %s changed", rule.ID))
		}
	}
	switch {
	case base.Environment.Compose != "" && current.Environment.Compose == "":
		weakened = append(weakened, fmt.Sprintf("environment %s removed", base.Environment.Compose))
	case base.Environment.Compose != "" && path.Clean(current.Environment.Compose) != path.Clean(base.Environment.Compose):
		weakened = append(weakened, fmt.Sprintf("environment changed from %s to %s", base.Environment.Compose, current.Environment.Compose))
	}
	switch {
	case base.FeatureMap != "" && current.FeatureMap == "":
		weakened = append(weakened, fmt.Sprintf("feature map %s removed", base.FeatureMap))
	case base.FeatureMap != "" && path.Clean(current.FeatureMap) != path.Clean(base.FeatureMap):
		weakened = append(weakened, fmt.Sprintf("feature map changed from %s to %s", base.FeatureMap, current.FeatureMap))
	}
	for _, glob := range base.E2ETests {
		if !contains(current.E2ETests, glob) {
			weakened = append(weakened, fmt.Sprintf("e2e_tests %s removed", glob))
		}
	}
	for _, dep := range base.Environment.Dependencies {
		var match *Dependency
		for i := range current.Environment.Dependencies {
			if current.Environment.Dependencies[i].Name == dep.Name {
				match = &current.Environment.Dependencies[i]
			}
		}
		switch {
		case match == nil:
			weakened = append(weakened, fmt.Sprintf("dependency %s removed", dep.Name))
		case !reflect.DeepEqual(*match, dep):
			weakened = append(weakened, fmt.Sprintf("dependency %s changed", dep.Name))
		}
	}
	for _, e := range base.SkillEvals {
		if _, found := current.SkillEvalFor(e.Skill); !found {
			weakened = append(weakened, fmt.Sprintf("skill eval %s removed", e.Skill))
		}
	}
	for _, driver := range base.Drivers {
		match, found := findDriver(current.Drivers, driver.Name)
		switch {
		case !found:
			weakened = append(weakened, fmt.Sprintf("driver %s removed", driver.Name))
		case !reflect.DeepEqual(match, driver):
			weakened = append(weakened, fmt.Sprintf("driver %s changed", driver.Name))
		}
	}
	violations := make([]Violation, 0, len(weakened))
	for _, detail := range weakened {
		violations = append(violations, Violation{Path: ConfigRelPath, Rule: RuleGuardrailsWeakened, Message: detail})
	}
	return violations
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func containsCleanPath(values []string, want string) bool {
	for _, value := range values {
		if path.Clean(value) == path.Clean(want) {
			return true
		}
	}
	return false
}

func findDriver(specs []DriverSpec, name string) (DriverSpec, bool) {
	for _, spec := range specs {
		if spec.Name == name {
			return spec, true
		}
	}
	return DriverSpec{}, false
}

func findCustomRule(rules []CustomRule, id string) (CustomRule, bool) {
	for _, rule := range rules {
		if rule.ID == id {
			return rule, true
		}
	}
	return CustomRule{}, false
}
