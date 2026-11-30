package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

type cliAgents struct {
	judgePass bool
	limitAt   string
	dedupe    string
	merge     string
	runs      []trust.AgentRun
}

func (a *cliAgents) Run(_ context.Context, run trust.AgentRun) trust.AgentResult {
	a.runs = append(a.runs, run)
	role, _, _ := strings.Cut(run.Prompt, "\n")
	role = strings.TrimPrefix(role, "ROLE: ")
	if role == a.limitAt {
		return trust.AgentResult{Status: trust.AgentLimited, Reason: "You've hit your 5-hour limit · resets 1:50am"}
	}
	switch role {
	case "exam":
		return trust.AgentResult{Status: trust.AgentDone, Output: `{"criteria": [{"id": "C1", "text": "adds a test"}]}`}
	case "judge":
		return trust.AgentResult{Status: trust.AgentDone, Output: `{"candidates": [{"candidate": 1, "criteria": [{"id": "C1", "pass": ` + map[bool]string{true: "true", false: "false"}[a.judgePass] + `, "why": "no test"}]}]}`}
	case "dedupe":
		return trust.AgentResult{Status: trust.AgentDone, Output: a.dedupe}
	case "merge":
		return trust.AgentResult{Status: trust.AgentDone, Output: a.merge}
	case "revise":
		return trust.AgentResult{Status: trust.AgentDone, Output: "---\nname: fix-bugs\n---\nRevised.\n"}
	}
	return trust.AgentResult{Status: trust.AgentDone, Output: "done"}
}

func useAgents(t *testing.T, a *cliAgents) {
	t.Helper()
	previous := trustAgents
	trustAgents = a
	t.Cleanup(func() { trustAgents = previous })
}

func evalProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", "---\nname: fix-bugs\n---\nWrite the test first.\n")
	writeProjectFile(t, root, "evals/fix-bugs.md", "Fix the off-by-one.\n")
	commitAll(t, root, "skill")
	return root
}

func TestSelectTrustEvalRunnerKeepsClaudeUnlessCursorIsAsked(t *testing.T) {
	fallback := trust.NewClaudeRunner()
	got, err := selectTrustEvalRunner("", "", fallback)
	if err != nil || got != fallback {
		t.Fatalf("default = %T, %v; want the Claude runner already in use", got, err)
	}
	fake := &cliAgents{}
	got, err = selectTrustEvalRunner("", "1", fake)
	if err != nil || got != fake {
		t.Fatalf("replaced runner = %T, %v; want it kept", got, err)
	}
	got, err = selectTrustEvalRunner("", "1", fallback)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.CursorRunner); !ok {
		t.Fatalf("inside Cursor = %T, want *CursorRunner", got)
	}
	got, err = selectTrustEvalRunner("claude-code", "1", fallback)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.ClaudeRunner); !ok {
		t.Fatalf("--agent claude-code = %T, want *ClaudeRunner", got)
	}
	got, err = selectTrustEvalRunner("cursor", "", fake)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(*trust.CursorRunner); !ok {
		t.Fatalf("--agent cursor = %T, want *CursorRunner", got)
	}
	if _, err := selectTrustEvalRunner("codex", "", fallback); err == nil {
		t.Fatal("--agent codex was accepted; the Codex exam stays the Claude one")
	}
}

func TestRunTrustEvalReportsAPassingSkill(t *testing.T) {
	root := evalProject(t)
	agents := &cliAgents{judgePass: true}
	useAgents(t, agents)

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--candidates", "1", "--model", "haiku")

	if err != nil || !strings.Contains(out, "trust eval: fix-bugs passed in 1 iteration (1 candidate)") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	for _, run := range agents.runs {
		if run.Model != "haiku" {
			t.Fatalf("run %q used model %q", run.Prompt[:12], run.Model)
		}
	}
}

func TestRunTrustEvalAsksForADecisionAfterTheLastIteration(t *testing.T) {
	root := evalProject(t)
	useAgents(t, &cliAgents{judgePass: false})

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--candidates", "1", "--iterations", "2")

	if err == nil || !strings.Contains(err.Error(), "trust eval: fix-bugs needs your decision: it still failed after 2 iterations") || !strings.Contains(out, "Candidate 1, C1: adds a test — no test") {
		t.Fatalf("err = %v, output %s", err, out)
	}
	if !strings.Contains(err.Error(), "gentle-ai trust eval --cwd") {
		t.Fatalf("err = %v, want the rerun command", err)
	}
}

func TestRunTrustEvalPausesOnTheUsageLimit(t *testing.T) {
	root := evalProject(t)
	useAgents(t, &cliAgents{limitAt: "exam"})

	_, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md")

	if err == nil || !strings.Contains(err.Error(), "trust eval: paused by the usage limit (You've hit your 5-hour limit · resets 1:50am); rerun 'gentle-ai trust eval") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTrustEvalRejectsBadOptions(t *testing.T) {
	root := evalProject(t)
	useAgents(t, &cliAgents{})
	for _, args := range [][]string{
		{"eval", "--cwd", root, "--task", "evals/fix-bugs.md"},
		{"eval", "--cwd", root, "--skill", "skills/fix-bugs"},
		{"eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--candidates", "4"},
		{"eval", "--cwd", root, "--skill", "skills/fix-bugs", "--task", "evals/fix-bugs.md", "--iterations", "x"},
	} {
		if _, err := runTrustCapture(args...); err == nil || !strings.Contains(err.Error(), "usage: gentle-ai trust eval --cwd <project-root> --skill <skill-folder> --task <task-file>") {
			t.Fatalf("args %q: err = %v", args, err)
		}
	}
	if _, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/none", "--task", "evals/fix-bugs.md"); err == nil || !strings.Contains(err.Error(), "trust eval: skills/none has no SKILL.md") {
		t.Fatalf("missing skill: err = %v", err)
	}
}

func TestRunTrustEvalMergesADuplicateSkillIntoTheExistingOne(t *testing.T) {
	root := evalProject(t)
	enableTrust(t, root, "version: 1\nenabled: true\nskill_evals:\n  - skill: skills/fix-bugs\n    task: evals/fix-bugs.md\n")
	commitAll(t, root, "trust")
	writeProjectFile(t, root, "skills/test-first/SKILL.md", "---\nname: test-first\n---\nTest first.\n")
	useAgents(t, &cliAgents{judgePass: true, merge: "---\nname: fix-bugs\n---\nMerged.\n", dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "both write the test first"}`})

	writeProjectFile(t, root, "evals/test-first.md", "Fix the empty-list crash.\n")
	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/test-first", "--task", "evals/test-first.md", "--candidates", "1")

	want := "trust eval: test-first does the same job as skills/fix-bugs (both write the test first); merged into it, the merge passed in 1 iteration (1 candidate) on evals/test-first.md and evals/fix-bugs.md, the task of skills/fix-bugs, and skills/test-first was removed; review skills/fix-bugs/SKILL.md before you commit it"
	if err != nil || !strings.Contains(out, want) {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
	if out, err := runTrustCapture("check", "--cwd", root); err != nil {
		t.Fatalf("check after the merge: err = %v, output %s", err, out)
	}
}

func TestRunTrustEvalRenamesASkillThatReusesAName(t *testing.T) {
	root := evalProject(t)
	writeProjectFile(t, root, "skills/fix-bugs-v2/SKILL.md", "---\nname: fix-bugs\n---\nDeploy.\n")
	useAgents(t, &cliAgents{judgePass: true, dedupe: `{"duplicate_of": "", "why": "deploys"}`})

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/fix-bugs-v2", "--task", "evals/fix-bugs.md", "--candidates", "1")

	want := "trust eval: the name fix-bugs is taken by another skill, so skills/fix-bugs-v2 is now named fix-bugs-v2"
	if err != nil || !strings.Contains(out, want) || !strings.Contains(out, "trust eval: fix-bugs-v2 passed in 1 iteration") {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
}

func TestRunTrustEvalSaysWhenTheMergedIntoSkillHasNoTask(t *testing.T) {
	root := evalProject(t)
	writeProjectFile(t, root, "skills/test-first/SKILL.md", "---\nname: test-first\n---\nTest first.\n")
	useAgents(t, &cliAgents{judgePass: true, merge: "---\nname: fix-bugs\n---\nMerged.\n", dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same"}`})

	out, err := runTrustCapture("eval", "--cwd", root, "--skill", "skills/test-first", "--task", "evals/fix-bugs.md", "--candidates", "1")

	want := "trust eval: skills/fix-bugs has no skill_evals task in .gentle-ai/trust.yaml, so only evals/fix-bugs.md proved the merge; add its task so a later merge also proves the bug it was made for"
	if err != nil || !strings.Contains(out, want) {
		t.Fatalf("err = %v, output %s\nwant %s", err, out, want)
	}
}
