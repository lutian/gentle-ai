package trust

import (
	"fmt"
	"path"
	"strings"
)

// RuleSkillUnproven blocks a changed SKILL.md that has no passing eval of
// its current content, so an agent never builds on a skill nobody proved.
const RuleSkillUnproven = "skill-unproven"

// SkillEval names the task the candidates of a skill's eval do.
type SkillEval struct {
	Skill string `yaml:"skill"`
	Task  string `yaml:"task"`
}

func validateSkillEvals(evals []SkillEval) error {
	seen := map[string]bool{}
	records := map[string]string{}
	for _, e := range evals {
		if !isProjectRelative(e.Skill) {
			return fmt.Errorf("skill_evals: skill %s must be project-relative", e.Skill)
		}
		if e.Task == "" {
			return fmt.Errorf("skill_evals: %s needs task, the file the candidates do", e.Skill)
		}
		if !isProjectRelative(e.Task) {
			return fmt.Errorf("skill_evals: task %s must be project-relative", e.Task)
		}
		key := path.Clean(e.Skill)
		if seen[key] {
			return fmt.Errorf("skill_evals: %s is listed twice", key)
		}
		seen[key] = true
		record := SkillEvalRecordRelPath(key)
		if other, taken := records[record]; taken {
			return fmt.Errorf("skill_evals: %s and %s would share the record %s; rename one folder", other, key, record)
		}
		records[record] = key
	}
	return nil
}

// SkillEvalFor returns the eval entry of the skill folder dir.
func (c Config) SkillEvalFor(dir string) (SkillEval, bool) {
	for _, e := range c.SkillEvals {
		if path.Clean(e.Skill) == path.Clean(dir) {
			return e, true
		}
	}
	return SkillEval{}, false
}

// SkillFileName is the file whose change asks for a new eval.
const SkillFileName = "SKILL.md"

// IsSkillFile reports whether rel is a skill's SKILL.md.
func IsSkillFile(rel string) bool {
	return path.Base(rel) == SkillFileName
}

// SkillEvalRecordRelPath is where the record of the skill in dir is stored.
func SkillEvalRecordRelPath(dir string) string {
	return EvalRecordsRelPath + "/" + path.Base(dir) + ".json"
}

// CheckSkillEval returns the violation of a changed skill: dir is its folder,
// content its current SKILL.md and record the stored eval (nil if none).
func CheckSkillEval(root string, cfg Config, dir string, content []byte, record *EvalRecord) (Violation, bool) {
	file := path.Join(dir, SkillFileName)
	entry, found := cfg.SkillEvalFor(dir)
	if !found {
		return Violation{Path: file, Line: 1, Rule: RuleSkillUnproven, Message: fmt.Sprintf("the skill changed but no skill_evals entry names the task its eval runs; add {skill: %s, task: <task-file>} to %s and run 'gentle-ai trust eval --cwd %s --skill %s --task <task-file>'", dir, ConfigRelPath, root, dir)}, true
	}
	rerun := fmt.Sprintf("'gentle-ai trust eval --cwd %s --skill %s --task %s'", root, dir, entry.Task)
	hash := SkillContentHash(content)
	var message string
	switch {
	case record == nil || record.ContentHash != hash:
		message = fmt.Sprintf("the skill changed and has no passing eval of this version; run %s and commit %s", rerun, SkillEvalRecordRelPath(dir))
	case record.Status == EvalPassed:
		return Violation{}, false
	case record.Status == EvalNeedsDecision && record.MergedInto != "":
		message = fmt.Sprintf("needs your decision: it does the same job as %s, and their merge still failed after %d iterations; change the skills or the task and rerun %s", record.MergedInto, record.Iterations, rerun)
	case record.Status == EvalNeedsDecision && record.Iterations == 0:
		message = fmt.Sprintf("needs your decision: %s; then rerun %s", record.Detail, rerun)
	case record.Status == EvalNeedsDecision:
		message = fmt.Sprintf("needs your decision: the eval of this version still failed after %d iterations; change the skill or the task and rerun %s", record.Iterations, rerun)
	case record.Status == EvalPaused:
		message = fmt.Sprintf("the eval of this version was paused by the usage limit; rerun %s after it resets", rerun)
	default:
		message = fmt.Sprintf("the eval record has an unknown status %q; rerun %s", strings.TrimSpace(string(record.Status)), rerun)
	}
	return Violation{Path: file, Line: 1, Rule: RuleSkillUnproven, Message: message}, true
}
