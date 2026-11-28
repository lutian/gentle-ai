package trust

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// scriptedAgents answers each role from the prompt's first line.
type scriptedAgents struct {
	mu             sync.Mutex
	prompts        map[string][]string
	skillsSeen     []string
	judge          func(call int) string
	revise         string
	limitAt        string
	judgeCalls     int
	candidateDirs  []string
	candidate      func(call int, run AgentRun) AgentResult
	candidateCalls int
	limitOnce      bool
}

func (s *scriptedAgents) Run(_ context.Context, run AgentRun) AgentResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	role, _, _ := strings.Cut(run.Prompt, "\n")
	role = strings.TrimPrefix(role, "ROLE: ")
	if s.prompts == nil {
		s.prompts = map[string][]string{}
	}
	s.prompts[role] = append(s.prompts[role], run.Prompt)
	if role == s.limitAt {
		if s.limitOnce {
			s.limitAt = ""
		}
		return AgentResult{Status: AgentLimited, Reason: "You've hit your 5-hour limit · resets 1:50am"}
	}
	switch role {
	case "exam":
		return AgentResult{Status: AgentDone, Output: "Here it is:\n```json\n{\"criteria\": [{\"id\": \"C1\", \"text\": \"adds a test before the fix\"}, {\"id\": \"C2\", \"text\": \"the fix makes the test pass\"}]}\n```"}
	case "candidate":
		s.candidateDirs = append(s.candidateDirs, run.Dir)
		s.candidateCalls++
		if s.candidate != nil {
			if result := s.candidate(s.candidateCalls, run); result.Status != "" {
				return result
			}
		}
		skill, _ := os.ReadFile(filepath.Join(run.Dir, ".claude", "skills", "fix-bugs", "SKILL.md"))
		s.skillsSeen = append(s.skillsSeen, string(skill))
		_ = os.WriteFile(filepath.Join(run.Dir, "fix_test.go"), []byte("package x // candidate work\n"), 0o644)
		return AgentResult{Status: AgentDone, Output: "wrote the test and the fix"}
	case "judge":
		s.judgeCalls++
		return AgentResult{Status: AgentDone, Output: s.judge(s.judgeCalls)}
	case "revise":
		return AgentResult{Status: AgentDone, Output: s.revise}
	}
	return AgentResult{Status: AgentFailed, Reason: "unknown role " + role}
}

func verdict(candidates int, pass bool) string {
	var out []string
	for i := 1; i <= candidates; i++ {
		out = append(out, fmt.Sprintf(`{"candidate": %d, "criteria": [{"id": "C1", "pass": true, "why": "test first"}, {"id": "C2", "pass": %t, "why": "the test still fails"}]}`, i, pass))
	}
	return `{"candidates": [` + strings.Join(out, ", ") + `]}`
}

func evalRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := t.TempDir()
	skill := filepath.Join(repo, "skills", "fix-bugs")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: fix-bugs\n---\nWrite the test first.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "task.md"), []byte("Fix the off-by-one in items.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return repo, skill
}

func evalRequest(repo, skill string) EvalRequest {
	return EvalRequest{Root: repo, Skill: skill, Task: filepath.Join(repo, "task.md"), Candidates: 2, Iterations: 3, RecordDir: filepath.Join(repo, EvalRecordsRelPath)}
}

func TestRunEvalPassesWhenEveryCandidateMeetsEveryCriterion(t *testing.T) {
	repo, skill := evalRepo(t)
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.Iterations != 1 {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if len(agents.prompts["exam"]) != 1 || !strings.Contains(agents.prompts["exam"][0], "Fix the off-by-one in items.") || !strings.Contains(agents.prompts["exam"][0], "Write the test first.") {
		t.Fatalf("exam prompt = %q", agents.prompts["exam"])
	}
	if len(agents.prompts["candidate"]) != 2 || len(agents.skillsSeen) != 2 || !strings.Contains(agents.skillsSeen[0], "Write the test first.") {
		t.Fatalf("candidates = %d, skills seen %q", len(agents.prompts["candidate"]), agents.skillsSeen)
	}
	judge := agents.prompts["judge"][0]
	for _, want := range []string{"C1: adds a test before the fix", "Candidate 1", "Candidate 2", "fix_test.go", "package x // candidate work", "wrote the test and the fix"} {
		if !strings.Contains(judge, want) {
			t.Fatalf("judge prompt misses %q:\n%s", want, judge)
		}
	}
	if strings.Contains(judge, ".claude/skills") {
		t.Fatalf("the installed skill leaked into the candidate diff:\n%s", judge)
	}
	record, found, err := ReadEvalRecord(evalRequest(repo, skill).RecordDir, "fix-bugs")
	if err != nil || !found || record.Status != EvalPassed || record.ContentHash != SkillContentHash([]byte("---\nname: fix-bugs\n---\nWrite the test first.\n")) {
		t.Fatalf("record = %#v, found %v, err %v", record, found, err)
	}
	for _, dir := range agents.candidateDirs {
		if strings.HasPrefix(dir, repo) || strings.Contains(filepath.ToSlash(dir), "/.git/") {
			t.Fatalf("candidate worktree %s is inside the repository; Claude Code refuses writes under .git", dir)
		}
	}
	out, _ := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").Output()
	if strings.Count(string(out), "worktree ") != 1 {
		t.Fatalf("candidate worktrees left behind:\n%s", out)
	}
}

func TestRunEvalRevisesTheSkillAndKeepsThePassingRevision(t *testing.T) {
	repo, skill := evalRepo(t)
	revised := "---\nname: fix-bugs\n---\nWrite the test first, then run it until it passes.\n"
	agents := &scriptedAgents{judge: func(call int) string { return verdict(2, call > 1) }, revise: "```markdown\n" + revised + "```"}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.Iterations != 2 || !report.Revised {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if !strings.Contains(agents.prompts["revise"][0], "C2: the fix makes the test pass") || !strings.Contains(agents.prompts["revise"][0], "the test still fails") {
		t.Fatalf("revise prompt = %s", agents.prompts["revise"][0])
	}
	if len(agents.skillsSeen) != 4 || !strings.Contains(agents.skillsSeen[2], "run it until it passes") {
		t.Fatalf("skills seen = %q", agents.skillsSeen)
	}
	content, _ := os.ReadFile(filepath.Join(skill, "SKILL.md"))
	if string(content) != revised {
		t.Fatalf("skill = %q, want the passing revision", content)
	}
	if len(agents.prompts["exam"]) != 1 {
		t.Fatalf("exam written %d times, want once", len(agents.prompts["exam"]))
	}
}

func TestRunEvalNeedsADecisionAfterTheLastFailedIteration(t *testing.T) {
	repo, skill := evalRepo(t)
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, false) }, revise: "---\nname: fix-bugs\n---\nTry harder.\n"}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalNeedsDecision || report.Iterations != 3 || len(agents.prompts["revise"]) != 2 {
		t.Fatalf("report = %#v, err = %v, revisions %d", report, err, len(agents.prompts["revise"]))
	}
	if !strings.Contains(report.Detail, "C2: the fix makes the test pass") {
		t.Fatalf("detail = %q", report.Detail)
	}
	content, _ := os.ReadFile(filepath.Join(skill, "SKILL.md"))
	if string(content) != "---\nname: fix-bugs\n---\nWrite the test first.\n" {
		t.Fatalf("a failing revision replaced the skill: %q", content)
	}
	record, _, _ := ReadEvalRecord(evalRequest(repo, skill).RecordDir, "fix-bugs")
	if record.Status != EvalNeedsDecision {
		t.Fatalf("record = %#v", record)
	}
}

func TestRunEvalPausesOnAUsageLimit(t *testing.T) {
	repo, skill := evalRepo(t)
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, limitAt: "judge"}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPaused || !strings.Contains(report.Detail, "resets 1:50am") {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	record, _, _ := ReadEvalRecord(evalRequest(repo, skill).RecordDir, "fix-bugs")
	if record.Status != EvalPaused {
		t.Fatalf("record = %#v", record)
	}
}

func TestRunEvalRejectsLimitsAboveThree(t *testing.T) {
	repo, skill := evalRepo(t)
	for _, req := range []EvalRequest{
		func() EvalRequest { r := evalRequest(repo, skill); r.Candidates = 4; return r }(),
		func() EvalRequest { r := evalRequest(repo, skill); r.Iterations = 0; return r }(),
	} {
		if _, err := RunEval(context.Background(), req, &scriptedAgents{}); err == nil || !strings.Contains(err.Error(), "between 1 and 3") {
			t.Fatalf("request %+v: err = %v", req, err)
		}
	}
}

func TestRunEvalFailsOnAJudgeThatIsNotJSON(t *testing.T) {
	repo, skill := evalRepo(t)
	agents := &scriptedAgents{judge: func(int) string { return "they all look fine" }}

	_, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err == nil || !strings.Contains(err.Error(), "the judge did not return a verdict") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunEvalResumesAPausedEvalWithItsExamAndRevision(t *testing.T) {
	repo, skill := evalRepo(t)
	revised := "---\nname: fix-bugs\n---\nRevised once.\n"
	agents := &scriptedAgents{judge: func(call int) string { return verdict(2, call > 1) }, revise: revised}
	agents.candidate = func(call int, _ AgentRun) AgentResult {
		if call == 3 {
			return AgentResult{Status: AgentLimited, Reason: "You've hit your 5-hour limit · resets 1:50am"}
		}
		return AgentResult{}
	}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)
	if err != nil || report.Status != EvalPaused || report.Iterations != 2 {
		t.Fatalf("first run: report = %#v, err = %v", report, err)
	}
	agents.candidate = nil

	report, err = RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.Iterations != 2 || !report.Revised {
		t.Fatalf("resumed run: report = %#v, err = %v", report, err)
	}
	if len(agents.prompts["exam"]) != 1 || len(agents.prompts["revise"]) != 1 {
		t.Fatalf("exam written %d times and skill revised %d times, want once each", len(agents.prompts["exam"]), len(agents.prompts["revise"]))
	}
	last := agents.skillsSeen[len(agents.skillsSeen)-1]
	if last != revised {
		t.Fatalf("the resumed iteration used %q, want the revision", last)
	}
}

func TestRunEvalPausesWhenOneCandidateIsLimitedAndAnotherFails(t *testing.T) {
	repo, skill := evalRepo(t)
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}
	agents.candidate = func(call int, _ AgentRun) AgentResult {
		if call == 1 {
			return AgentResult{Status: AgentFailed, Reason: "claude did not finish within 30m0s"}
		}
		return AgentResult{Status: AgentLimited, Reason: "You've hit your 5-hour limit · resets 1:50am"}
	}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPaused {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
}

func TestRunEvalCountsACandidateThatCouldNotRunAsAFailure(t *testing.T) {
	repo, skill := evalRepo(t)
	agents := &scriptedAgents{judge: func(int) string { return verdict(1, true) }, revise: "---\nname: fix-bugs\n---\nShorter steps.\n"}
	agents.candidate = func(_ int, run AgentRun) AgentResult {
		if filepath.Base(run.Dir) == "candidate-2" {
			return AgentResult{Status: AgentFailed, Reason: "claude did not finish within 30m0s"}
		}
		return AgentResult{}
	}
	req := evalRequest(repo, skill)
	req.Iterations = 1

	report, err := RunEval(context.Background(), req, agents)

	if err != nil || report.Status != EvalNeedsDecision || !strings.Contains(report.Detail, "Candidate 2 could not run: claude did not finish within 30m0s") {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if strings.Contains(agents.prompts["judge"][0], "Candidate 2") {
		t.Fatalf("the judge saw the candidate that did not run:\n%s", agents.prompts["judge"][0])
	}
}

func TestRunEvalSeesTheWorkOfACandidateThatCommits(t *testing.T) {
	repo, skill := evalRepo(t)
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}
	agents.candidate = func(_ int, run AgentRun) AgentResult {
		_ = os.WriteFile(filepath.Join(run.Dir, "committed.go"), []byte("package x // committed work\n"), 0o644)
		for _, args := range [][]string{{"add", "committed.go"}, {"-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "-m", "work"}} {
			if out, err := exec.Command("git", append([]string{"-C", run.Dir}, args...)...).CombinedOutput(); err != nil {
				return AgentResult{Status: AgentFailed, Reason: string(out)}
			}
		}
		return AgentResult{Status: AgentDone, Output: "committed"}
	}

	if _, err := RunEval(context.Background(), evalRequest(repo, skill), agents); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(agents.prompts["judge"][0], "package x // committed work") {
		t.Fatalf("the judge did not see the committed work:\n%s", agents.prompts["judge"][0])
	}
}

func TestRunEvalStoppedByTheCallerKeepsThePausedRecord(t *testing.T) {
	repo, skill := evalRepo(t)
	req := evalRequest(repo, skill)
	agents := &scriptedAgents{judge: func(int) string { return verdict(1, true) }, limitAt: "judge"}
	if report, err := RunEval(context.Background(), req, agents); err != nil || report.Status != EvalPaused {
		t.Fatalf("setup: report = %#v, err = %v", report, err)
	}
	before, err := os.ReadFile(filepath.Join(req.RecordDir, "fix-bugs.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	agents.limitAt = ""
	agents.candidate = func(int, AgentRun) AgentResult {
		cancel()
		return AgentResult{Status: AgentFailed, Reason: "claude stopped: context canceled"}
	}

	report, err := RunEval(ctx, req, agents)

	if err == nil || !strings.Contains(err.Error(), "the eval was stopped") || report.Status == EvalNeedsDecision {
		t.Fatalf("report = %#v, err = %v; want a stop, not an outcome", report, err)
	}
	after, _ := os.ReadFile(filepath.Join(req.RecordDir, "fix-bugs.json"))
	if string(after) != string(before) {
		t.Fatalf("the stop rewrote the record:\nbefore %s\nafter  %s", before, after)
	}
}
