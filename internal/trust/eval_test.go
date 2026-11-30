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
	dedupe         string
	merge          string
	judgeFor       func(prompt string) string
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
		cursorSkill, _ := os.ReadFile(filepath.Join(run.Dir, ".cursor", "skills", "fix-bugs", "SKILL.md"))
		if string(cursorSkill) != string(skill) {
			return AgentResult{Status: AgentFailed, Reason: "cursor-agent skill copy missing"}
		}
		s.skillsSeen = append(s.skillsSeen, string(skill))
		_ = os.WriteFile(filepath.Join(run.Dir, "fix_test.go"), []byte("package x // candidate work\n"), 0o644)
		return AgentResult{Status: AgentDone, Output: "wrote the test and the fix"}
	case "judge":
		s.judgeCalls++
		if s.judgeFor != nil {
			return AgentResult{Status: AgentDone, Output: s.judgeFor(run.Prompt)}
		}
		return AgentResult{Status: AgentDone, Output: s.judge(s.judgeCalls)}
	case "revise":
		return AgentResult{Status: AgentDone, Output: s.revise}
	case "dedupe":
		if s.dedupe == "" {
			return AgentResult{Status: AgentDone, Output: `{"duplicate_of": "", "why": "different purpose"}`}
		}
		return AgentResult{Status: AgentDone, Output: s.dedupe}
	case "merge":
		return AgentResult{Status: AgentDone, Output: s.merge}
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
	if strings.Contains(judge, ".claude/skills") || strings.Contains(judge, ".cursor/skills") {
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

const mergedSkill = "---\nname: fix-bugs\n---\nWrite the test first. Run it and show it failing before the fix.\n"

func addNewSkill(t *testing.T, repo, folder, content string) string {
	t.Helper()
	dir := filepath.Join(repo, filepath.FromSlash(folder))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readSkill(t *testing.T, repo, folder string) string {
	t.Helper()
	content, _ := os.ReadFile(filepath.Join(repo, filepath.FromSlash(folder), "SKILL.md"))
	return string(content)
}

func TestRunEvalSkipsDedupeForASkillAlreadyCommitted(t *testing.T) {
	repo, skill := evalRepo(t)
	addNewSkill(t, repo, "skills/other", "---\nname: other\ndescription: Something else.\n---\nOther.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}

	if _, err := RunEval(context.Background(), evalRequest(repo, skill), agents); err != nil {
		t.Fatal(err)
	}
	if len(agents.prompts["dedupe"]) != 0 {
		t.Fatalf("dedupe ran for a committed skill")
	}
}

func TestRunEvalMergesANewSkillIntoTheSkillItDuplicates(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/test-first", "---\nname: test-first\ndescription: Write a failing test, then fix.\n---\nShow the failing run.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: "```markdown\n" + mergedSkill + "```\n",
		dedupe: "```json\n{\"duplicate_of\": \"skills/fix-bugs\", \"why\": \"both write the test before the fix.\"}\n```"}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.MergedInto != "skills/fix-bugs" || !report.Revised {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	dedupe := agents.prompts["dedupe"][0]
	for _, part := range []string{"## Existing skill skills/fix-bugs", "Write the test first.", "Write a failing test, then fix.", "same or a similar job"} {
		if !strings.Contains(dedupe, part) {
			t.Fatalf("dedupe prompt misses %q:\n%s", part, dedupe)
		}
	}
	if strings.Contains(dedupe, "## Existing skill skills/test-first") {
		t.Fatalf("the new skill was compared with itself:\n%s", dedupe)
	}
	merge := agents.prompts["merge"][0]
	for _, part := range []string{"Write the test first.", "Show the failing run.", "both write the test before the fix", "keep the name fix-bugs"} {
		if !strings.Contains(merge, part) {
			t.Fatalf("merge prompt misses %q:\n%s", part, merge)
		}
	}
	for _, seen := range agents.skillsSeen {
		if seen != mergedSkill {
			t.Fatalf("a candidate used %q, want the merged skill", seen)
		}
	}
	if got := readSkill(t, repo, "skills/fix-bugs"); got != mergedSkill {
		t.Fatalf("skills/fix-bugs = %q, want the merged skill", got)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatalf("the merged-away skill is still there: %v", err)
	}
	record, found, _ := ReadEvalRecord(evalRequest(repo, skill).RecordDir, "fix-bugs")
	if !found || record.Status != EvalPassed || record.ContentHash != SkillContentHash([]byte(mergedSkill)) {
		t.Fatalf("record = %#v", record)
	}
	if _, found, _ := ReadEvalRecord(evalRequest(repo, skill).RecordDir, "test-first"); found {
		t.Fatalf("the merged-away skill kept a record")
	}
}

func TestRunEvalSendsAReusedNameToTheSameAnalysis(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/fix-bugs-v2", "---\nname: fix-bugs\n---\nAgain.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: mergedSkill,
		dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.MergedInto != "skills/fix-bugs" {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if !strings.Contains(agents.prompts["dedupe"][0], "skills/fix-bugs already uses the name fix-bugs") {
		t.Fatalf("dedupe prompt does not flag the reused name:\n%s", agents.prompts["dedupe"][0])
	}
}

func TestRunEvalRenamesASkillThatReusesANameForADifferentJob(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/fix-bugs-v2", "---\nname: fix-bugs\ndescription: Deploy.\n---\nDeploy.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}
	var seen []string
	agents.candidate = func(_ int, run AgentRun) AgentResult {
		content, _ := os.ReadFile(filepath.Join(run.Dir, ".claude", "skills", "fix-bugs-v2", "SKILL.md"))
		seen = append(seen, string(content))
		return AgentResult{}
	}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.RenamedFrom != "fix-bugs" {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	want := "---\nname: fix-bugs-v2\ndescription: Deploy.\n---\nDeploy.\n"
	if got := readSkill(t, repo, "skills/fix-bugs-v2"); got != want {
		t.Fatalf("SKILL.md = %q, want %q", got, want)
	}
	if len(seen) != 2 {
		t.Fatalf("candidates = %d", len(seen))
	}
	for _, content := range seen {
		if !strings.Contains(content, "name: fix-bugs-v2") {
			t.Fatalf("a candidate used the old name: %q", content)
		}
	}
}

func TestRunEvalPicksAFreeNameWhenTheFolderNameIsTakenToo(t *testing.T) {
	repo, _ := evalRepo(t)
	addNewSkill(t, repo, "other/deploy", "---\nname: deploy\n---\nOther deploy.\n")
	skill := addNewSkill(t, repo, "skills/deploy", "---\nname: fix-bugs\n---\nDeploy.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || !strings.Contains(readSkill(t, repo, "skills/deploy"), "name: deploy-2\n") {
		t.Fatalf("report = %#v, err = %v, skill %q", report, err, readSkill(t, repo, "skills/deploy"))
	}
}

func TestRunEvalGoesOnWithADistinctNewSkill(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/deploy", "---\nname: deploy\ndescription: Ship it.\n---\nDeploy.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.MergedInto != "" || len(agents.prompts["dedupe"]) != 1 || len(agents.prompts["merge"]) != 0 {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
}

func TestRunEvalKeepsBothSkillsWhenTheMergeStillFails(t *testing.T) {
	repo, _ := evalRepo(t)
	newSkill := "---\nname: test-first\n---\nShow the failing run.\n"
	skill := addNewSkill(t, repo, "skills/test-first", newSkill)
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, false) }, merge: mergedSkill,
		dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`}
	req := evalRequest(repo, skill)
	req.Iterations = 1

	report, err := RunEval(context.Background(), req, agents)

	if err != nil || report.Status != EvalNeedsDecision || report.MergedInto != "skills/fix-bugs" {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if readSkill(t, repo, "skills/fix-bugs") != "---\nname: fix-bugs\n---\nWrite the test first.\n" || readSkill(t, repo, "skills/test-first") != newSkill {
		t.Fatalf("a failed merge changed the skills")
	}
}

func TestRunEvalResumesAPausedMergeWithoutMergingAgain(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/test-first", "---\nname: test-first\n---\nShow the failing run.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: mergedSkill,
		dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`}
	agents.candidate = func(call int, _ AgentRun) AgentResult {
		if call == 1 {
			return AgentResult{Status: AgentLimited, Reason: "You've hit your 5-hour limit · resets 1:50am"}
		}
		return AgentResult{}
	}
	if report, err := RunEval(context.Background(), evalRequest(repo, skill), agents); err != nil || report.Status != EvalPaused {
		t.Fatalf("first run: report = %#v, err = %v", report, err)
	}
	agents.candidate = nil

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || report.MergedInto != "skills/fix-bugs" {
		t.Fatalf("resumed: report = %#v, err = %v", report, err)
	}
	if len(agents.prompts["merge"]) != 1 || len(agents.prompts["exam"]) != 1 {
		t.Fatalf("merged %d times and wrote %d exams, want once each", len(agents.prompts["merge"]), len(agents.prompts["exam"]))
	}
	if readSkill(t, repo, "skills/fix-bugs") != mergedSkill {
		t.Fatalf("the resumed merge was not written")
	}
}

func TestRunEvalPausesWhenTheDedupeAgentHitsTheLimit(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/deploy", "---\nname: deploy\n---\nDeploy.\n")

	report, err := RunEval(context.Background(), evalRequest(repo, skill), &scriptedAgents{limitAt: "dedupe"})

	if err != nil || report.Status != EvalPaused {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
}

func TestRunEvalAcceptsTheSkillNameWhereTheFolderWasAskedFor(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/test-first", "---\nname: test-first\n---\nShow the failing run.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: mergedSkill,
		dedupe: `{"duplicate_of": "fix-bugs", "why": "same job"}`}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.MergedInto != "skills/fix-bugs" {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
}

func mergeWithOldTask(t *testing.T) (string, string, EvalRequest) {
	t.Helper()
	repo, _ := evalRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "old-task.md"), []byte("Fix the empty-list crash in items.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skill := addNewSkill(t, repo, "skills/test-first", "---\nname: test-first\n---\nShow the failing run.\n")
	req := evalRequest(repo, skill)
	req.SkillTasks = map[string]string{"skills/fix-bugs": filepath.Join(repo, "old-task.md")}
	return repo, skill, req
}

func TestRunEvalProvesAMergeOnTheTaskOfTheExistingSkillToo(t *testing.T) {
	repo, _, req := mergeWithOldTask(t)
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: mergedSkill,
		dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`}

	report, err := RunEval(context.Background(), req, agents)

	if err != nil || report.Status != EvalPassed || report.MergedInto != "skills/fix-bugs" || report.OldTaskMissing {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if len(agents.prompts["exam"]) != 2 || !strings.Contains(strings.Join(agents.prompts["exam"], "\n"), "Fix the empty-list crash") || !strings.Contains(strings.Join(agents.prompts["exam"], "\n"), "Fix the off-by-one") {
		t.Fatalf("want one exam per task, got %d:\n%s", len(agents.prompts["exam"]), strings.Join(agents.prompts["exam"], "\n---\n"))
	}
	candidates := strings.Join(agents.prompts["candidate"], "\n")
	if len(agents.prompts["candidate"]) != 4 || strings.Count(candidates, "Fix the empty-list crash") != 2 || strings.Count(candidates, "Fix the off-by-one") != 2 {
		t.Fatalf("want 2 candidates per task, got %d", len(agents.prompts["candidate"]))
	}
	if len(agents.prompts["judge"]) != 2 {
		t.Fatalf("want one judge per task, got %d", len(agents.prompts["judge"]))
	}
	if readSkill(t, repo, "skills/fix-bugs") != mergedSkill {
		t.Fatalf("the merge was not written")
	}
}

func TestRunEvalRevisesAMergeThatBreaksTheOldTask(t *testing.T) {
	repo, skill, req := mergeWithOldTask(t)
	req.Iterations = 1
	agents := &scriptedAgents{merge: mergedSkill, revise: mergedSkill,
		dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`,
		judgeFor: func(prompt string) string {
			return verdict(2, !strings.Contains(prompt, "Task old-task.md"))
		}}

	report, err := RunEval(context.Background(), req, agents)

	if err != nil || report.Status != EvalNeedsDecision || !strings.Contains(report.Detail, "Task old-task.md, Candidate 1, C2") || strings.Contains(report.Detail, "Task task.md") {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if readSkill(t, repo, "skills/fix-bugs") != "---\nname: fix-bugs\n---\nWrite the test first.\n" {
		t.Fatalf("a merge that broke the old task was written")
	}
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("the new skill was removed after a failed merge: %v", err)
	}
}

func TestRunEvalSaysWhenTheExistingSkillHasNoTask(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/test-first", "---\nname: test-first\n---\nShow the failing run.\n")
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: mergedSkill,
		dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed || !report.OldTaskMissing || len(agents.prompts["exam"]) != 1 {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
}

func TestRunEvalRunsOnlyItsOwnTaskWithoutAMerge(t *testing.T) {
	repo, skill := evalRepo(t)
	req := evalRequest(repo, skill)
	req.SkillTasks = map[string]string{"skills/fix-bugs": filepath.Join(repo, "task.md"), "skills/other": filepath.Join(repo, "other.md")}
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }}

	if _, err := RunEval(context.Background(), req, agents); err != nil || len(agents.prompts["exam"]) != 1 || len(agents.prompts["candidate"]) != 2 {
		t.Fatalf("err = %v, exams %d, candidates %d", err, len(agents.prompts["exam"]), len(agents.prompts["candidate"]))
	}
}

func TestRunEvalMovesTheSupportingFilesOfAMergedSkill(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/test-first", "---\nname: test-first\n---\nRun scripts/check.sh.\n")
	if err := os.MkdirAll(filepath.Join(skill, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "scripts", "check.sh"), []byte("#!/bin/sh\necho check\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var installed []string
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: mergedSkill,
		dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`}
	agents.candidate = func(_ int, run AgentRun) AgentResult {
		content, _ := os.ReadFile(filepath.Join(run.Dir, ".claude", "skills", "fix-bugs", "scripts", "check.sh"))
		installed = append(installed, string(content))
		return AgentResult{}
	}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	for _, content := range installed {
		if content != "#!/bin/sh\necho check\n" {
			t.Fatalf("a candidate did not get the merged skill's script: %q", installed)
		}
	}
	moved := filepath.Join(repo, "skills", "fix-bugs", "scripts", "check.sh")
	info, err := os.Stat(moved)
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the script was not moved into skills/fix-bugs with its mode: %v %v", info, err)
	}
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Fatalf("the merged-away folder is still there: %v", err)
	}
}

func TestRunEvalRenamesAConflictingFileOfAMergedSkill(t *testing.T) {
	repo, _ := evalRepo(t)
	skill := addNewSkill(t, repo, "skills/test-first", "---\nname: test-first\n---\nRead notes.md.\n")
	existing := filepath.Join(repo, "skills", "fix-bugs")
	for dir, content := range map[string]string{skill: "new\n", existing: "old\n"} {
		if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var installed []string
	agents := &scriptedAgents{judge: func(int) string { return verdict(2, true) }, merge: mergedSkill, dedupe: `{"duplicate_of": "skills/fix-bugs", "why": "same job"}`}
	agents.candidate = func(_ int, run AgentRun) AgentResult {
		content, _ := os.ReadFile(filepath.Join(run.Dir, ".claude", "skills", "fix-bugs", "notes.test-first.md"))
		installed = append(installed, string(content))
		return AgentResult{}
	}

	report, err := RunEval(context.Background(), evalRequest(repo, skill), agents)

	if err != nil || report.Status != EvalPassed {
		t.Fatalf("report = %#v, err = %v", report, err)
	}
	if !strings.Contains(agents.prompts["merge"][0], "notes.md of the new skill is now notes.test-first.md") {
		t.Fatalf("the merge agent was not told about the rename:\n%s", agents.prompts["merge"][0])
	}
	for _, content := range installed {
		if content != "new\n" {
			t.Fatalf("candidates did not get the renamed file: %q", installed)
		}
	}
	for rel, want := range map[string]string{"notes.md": "old\n", "notes.test-first.md": "new\n"} {
		if got, _ := os.ReadFile(filepath.Join(existing, rel)); string(got) != want {
			t.Fatalf("%s = %q, want %q", rel, got, want)
		}
	}
}
