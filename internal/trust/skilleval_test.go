package trust

import (
	"strings"
	"testing"
)

func TestParseConfigReadsSkillEvals(t *testing.T) {
	cfg, err := ParseConfig([]byte("version: 1\nenabled: true\nskill_evals:\n  - skill: skills/fix-bugs\n    task: evals/fix-bugs.md\n"))
	if err != nil || len(cfg.SkillEvals) != 1 || cfg.SkillEvals[0].Skill != "skills/fix-bugs" || cfg.SkillEvals[0].Task != "evals/fix-bugs.md" {
		t.Fatalf("cfg = %#v, err = %v", cfg.SkillEvals, err)
	}
	for body, want := range map[string]string{
		"  - skill: ../x\n    task: t.md\n": "skill_evals: skill ../x must be project-relative",
		"  - skill: skills/a\n":             "skill_evals: skills/a needs task, the file the candidates do",
		"  - skill: skills/a\n    task: t\n  - skill: skills/a/\n    task: u\n": "skill_evals: skills/a is listed twice",
		"  - skill: skills/a\n    task: t\n  - skill: more/a\n    task: u\n":    "skill_evals: skills/a and more/a would share the record .gentle-ai/evals/a.json; rename one folder",
	} {
		if _, err := ParseConfig([]byte("version: 1\nenabled: true\nskill_evals:\n" + body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: err = %v, want %q", body, err, want)
		}
	}
}

func TestConfigWeakeningReportsARemovedSkillEval(t *testing.T) {
	base := Config{Version: 1, Enabled: true, SkillEvals: []SkillEval{{Skill: "skills/fix-bugs", Task: "evals/fix-bugs.md"}}}
	current := base
	current.SkillEvals = nil

	if got := ConfigWeakening(base, current); len(got) != 1 || got[0].Message != "skill eval skills/fix-bugs removed" {
		t.Fatalf("weakening = %#v", got)
	}
	changed := base
	changed.SkillEvals = []SkillEval{{Skill: "./skills/fix-bugs", Task: "evals/other.md"}}
	if got := ConfigWeakening(base, changed); len(got) != 0 {
		t.Fatalf("a changed task is not a weakening: %#v", got)
	}
}

func TestCheckSkillEvalNamesAFailedMerge(t *testing.T) {
	cfg := Config{SkillEvals: []SkillEval{{Skill: "skills/test-first", Task: "evals/bug.md"}}}
	content := []byte("---\nname: test-first\n---\nx\n")
	record := EvalRecord{Status: EvalNeedsDecision, ContentHash: SkillContentHash(content), Iterations: 3, MergedInto: "skills/fix-bugs"}

	v, blocked := CheckSkillEval("/p", cfg, "skills/test-first", content, &record)

	want := "needs your decision: it does the same job as skills/fix-bugs, and their merge still failed after 3 iterations; change the skills or the task and rerun 'gentle-ai trust eval --cwd /p --skill skills/test-first --task evals/bug.md'"
	if !blocked || v.Message != want {
		t.Fatalf("v = %#v\nwant %s", v, want)
	}
}
