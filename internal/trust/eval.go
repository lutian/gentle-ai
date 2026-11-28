package trust

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// EvalStatus is how a skill eval ended.
type EvalStatus string

const (
	// EvalPassed means every candidate met every criterion of the exam.
	EvalPassed EvalStatus = "passed"
	// EvalNeedsDecision means the last iteration still failed; a person
	// decides what happens to the skill.
	EvalNeedsDecision EvalStatus = "needs-decision"
	// EvalPaused means a usage limit stopped the eval; rerun it after reset.
	EvalPaused EvalStatus = "paused"
)

// MaxEvalAgents and MaxEvalIterations are the limits the user set for evals.
const (
	MaxEvalAgents     = 3
	MaxEvalIterations = 3
)

// EvalCandidateTools are what a candidate may use inside its worktree.
var EvalCandidateTools = []string{"Read", "Write", "Edit", "Bash", "Glob", "Grep"}

// EvalRequest describes one eval of a skill against a task.
type EvalRequest struct {
	Root string
	// Skill is the folder with SKILL.md; its base name is the skill name.
	Skill      string
	Task       string
	Candidates int
	Iterations int
	// StateDir is gentle-trust's state folder under the git directory.
	StateDir         string
	Model            string
	CandidateTimeout time.Duration
}

// EvalReport is what RunEval found.
type EvalReport struct {
	Status     EvalStatus
	Iterations int
	// Revised is true when the passing skill is a coordinator revision,
	// already written back to SKILL.md.
	Revised bool
	Detail  string
}

// EvalRecord is the stored outcome for a skill; ContentHash ties a pass to
// the exact SKILL.md it proved.
type EvalRecord struct {
	Schema      string     `json:"schema"`
	Skill       string     `json:"skill"`
	ContentHash string     `json:"content_hash"`
	Status      EvalStatus `json:"status"`
	Iterations  int        `json:"iterations"`
	Detail      string     `json:"detail,omitempty"`
	At          string     `json:"at"`
}

// SkillContentHash identifies one version of a SKILL.md.
func SkillContentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func evalRecordPath(stateDir, skill string) string {
	return filepath.Join(stateDir, "evals", skill+".json")
}

// ReadEvalRecord returns the stored outcome of the skill's latest eval.
func ReadEvalRecord(stateDir, skill string) (EvalRecord, bool, error) {
	content, err := os.ReadFile(evalRecordPath(stateDir, skill))
	if errors.Is(err, fs.ErrNotExist) {
		return EvalRecord{}, false, nil
	}
	if err != nil {
		return EvalRecord{}, false, err
	}
	var record EvalRecord
	if err := json.Unmarshal(content, &record); err != nil {
		return EvalRecord{}, false, fmt.Errorf("read the eval record of %s: %w", skill, err)
	}
	return record, true, nil
}

func writeEvalRecord(stateDir string, record EvalRecord) error {
	record.Schema = "gentle-ai.trust-eval/v1"
	record.At = time.Now().UTC().Format(time.RFC3339)
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	target := evalRecordPath(stateDir, record.Skill)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, append(encoded, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

type evalCriterion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type evalCandidate struct {
	result AgentResult
	diff   string
	err    error
}

type evalVerdict struct {
	Candidates []struct {
		Candidate int `json:"candidate"`
		Criteria  []struct {
			ID   string `json:"id"`
			Pass bool   `json:"pass"`
			Why  string `json:"why"`
		} `json:"criteria"`
	} `json:"candidates"`
}

// RunEval writes an exam for the task, has candidates do it with the skill
// in their own worktrees, has a judge score them, and revises the skill
// until it passes or the iterations run out.
func RunEval(ctx context.Context, req EvalRequest, agents AgentRunner) (EvalReport, error) {
	if req.Candidates < 1 || req.Candidates > MaxEvalAgents || req.Iterations < 1 || req.Iterations > MaxEvalIterations {
		return EvalReport{}, fmt.Errorf("candidates and iterations must each be between 1 and 3, got %d and %d", req.Candidates, req.Iterations)
	}
	name := filepath.Base(req.Skill)
	skillFile := filepath.Join(req.Skill, "SKILL.md")
	original, err := os.ReadFile(skillFile)
	if err != nil {
		return EvalReport{}, fmt.Errorf("read the skill: %w", err)
	}
	task, err := os.ReadFile(req.Task)
	if err != nil {
		return EvalReport{}, fmt.Errorf("read the task: %w", err)
	}
	if req.CandidateTimeout == 0 {
		req.CandidateTimeout = 30 * time.Minute
	}
	pause := func(reason string, iterations int) (EvalReport, error) {
		report := EvalReport{Status: EvalPaused, Iterations: iterations, Detail: reason}
		return report, writeEvalRecord(req.StateDir, EvalRecord{Skill: name, ContentHash: SkillContentHash(original), Status: EvalPaused, Iterations: iterations, Detail: reason})
	}

	exam := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: "ROLE: exam\n" +
		"You write the exam for a skill eval. Read the task and the skill below and write the acceptance criteria an independent judge can check from a candidate's final message and diff alone. Each criterion is one observable outcome.\n" +
		"Reply with only JSON: {\"criteria\": [{\"id\": \"C1\", \"text\": \"...\"}]}\n\n## Task\n\n" + string(task) + "\n## Skill " + name + "\n\n" + string(original)})
	switch exam.Status {
	case AgentLimited:
		return pause(exam.Reason, 0)
	case AgentFailed:
		return EvalReport{}, fmt.Errorf("the exam could not be written: %s", exam.Reason)
	}
	var examDoc struct {
		Criteria []evalCriterion `json:"criteria"`
	}
	if err := json.Unmarshal([]byte(extractJSON(exam.Output)), &examDoc); err != nil || len(examDoc.Criteria) == 0 {
		return EvalReport{}, fmt.Errorf("the exam has no criteria: %s", firstLine(exam.Output))
	}
	var criteria strings.Builder
	for _, c := range examDoc.Criteria {
		fmt.Fprintf(&criteria, "- %s: %s\n", c.ID, c.Text)
	}

	// Candidate worktrees live outside the repository: Claude Code refuses
	// writes under a .git directory, where the state folder is.
	runDir, err := os.MkdirTemp("", "gentle-trust-eval-"+name+"-")
	if err != nil {
		return EvalReport{}, fmt.Errorf("create the candidates' folder: %w", err)
	}
	defer os.RemoveAll(runDir)
	current := original
	revised := false
	var failures []string
	for iteration := 1; iteration <= req.Iterations; iteration++ {
		candidates, err := runEvalCandidates(ctx, req, name, current, string(task), filepath.Join(runDir, fmt.Sprintf("iteration-%d", iteration)), agents)
		if err != nil {
			return EvalReport{}, err
		}
		for _, c := range candidates {
			if c.result.Status == AgentLimited {
				return pause(c.result.Reason, iteration)
			}
		}
		var judgePrompt strings.Builder
		judgePrompt.WriteString("ROLE: judge\nYou judge a skill eval. For each candidate, decide for every criterion whether its final message and diff show the outcome. Judge only what is shown.\n" +
			"Reply with only JSON: {\"candidates\": [{\"candidate\": 1, \"criteria\": [{\"id\": \"C1\", \"pass\": true, \"why\": \"...\"}]}]}\n\n## Criteria\n\n")
		judgePrompt.WriteString(criteria.String())
		for i, c := range candidates {
			fmt.Fprintf(&judgePrompt, "\n## Candidate %d\n\nFinal message:\n%s\n\nDiff:\n```diff\n%s\n```\n", i+1, c.result.Output, c.diff)
		}
		judged := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: judgePrompt.String()})
		switch judged.Status {
		case AgentLimited:
			return pause(judged.Reason, iteration)
		case AgentFailed:
			return EvalReport{}, fmt.Errorf("the judge could not run: %s", judged.Reason)
		}
		var v evalVerdict
		if err := json.Unmarshal([]byte(extractJSON(judged.Output)), &v); err != nil || len(v.Candidates) == 0 {
			return EvalReport{}, fmt.Errorf("the judge did not return a verdict: %s", firstLine(judged.Output))
		}
		failures = evalFailures(v, examDoc.Criteria, len(candidates))
		if len(failures) == 0 {
			if revised {
				if err := os.WriteFile(skillFile, current, 0o644); err != nil {
					return EvalReport{}, fmt.Errorf("write the passing revision of the skill: %w", err)
				}
			}
			report := EvalReport{Status: EvalPassed, Iterations: iteration, Revised: revised}
			return report, writeEvalRecord(req.StateDir, EvalRecord{Skill: name, ContentHash: SkillContentHash(current), Status: EvalPassed, Iterations: iteration})
		}
		if iteration == req.Iterations {
			break
		}
		revision := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: "ROLE: revise\n" +
			"You maintain the skill below. Candidates that used it failed these criteria of the exam. Rewrite the skill so the next candidates meet every criterion; keep what already works.\n" +
			"Reply with only the full new SKILL.md, frontmatter included.\n\n## Criteria\n\n" + criteria.String() + "\n## Failures\n\n" + strings.Join(failures, "\n") + "\n\n## Skill " + name + "\n\n" + string(current)})
		switch revision.Status {
		case AgentLimited:
			return pause(revision.Reason, iteration)
		case AgentFailed:
			return EvalReport{}, fmt.Errorf("the skill could not be revised: %s", revision.Reason)
		}
		next := stripFence(revision.Output)
		if strings.TrimSpace(next) == "" {
			return EvalReport{}, errors.New("the revision of the skill is empty")
		}
		current, revised = []byte(next), true
	}
	detail := strings.Join(failures, "\n")
	report := EvalReport{Status: EvalNeedsDecision, Iterations: req.Iterations, Detail: detail}
	return report, writeEvalRecord(req.StateDir, EvalRecord{Skill: name, ContentHash: SkillContentHash(original), Status: EvalNeedsDecision, Iterations: req.Iterations, Detail: detail})
}

func runEvalCandidates(ctx context.Context, req EvalRequest, name string, skill []byte, task, dir string, agents AgentRunner) ([]evalCandidate, error) {
	dirs := make([]string, req.Candidates)
	defer func() {
		for _, d := range dirs {
			if d != "" {
				_ = RemoveWorktree(context.Background(), req.Root, d)
			}
		}
	}()
	for i := range dirs {
		wt := filepath.Join(dir, fmt.Sprintf("candidate-%d", i+1))
		if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
			return nil, err
		}
		if err := AddWorktree(ctx, req.Root, wt, "HEAD"); err != nil {
			return nil, err
		}
		dirs[i] = wt
		if err := installEvalSkill(req.Skill, name, skill, wt); err != nil {
			return nil, err
		}
	}
	results := make([]evalCandidate, len(dirs))
	var wg sync.WaitGroup
	for i, wt := range dirs {
		wg.Add(1)
		go func(i int, wt string) {
			defer wg.Done()
			results[i].result = agents.Run(ctx, AgentRun{Dir: wt, Model: req.Model, Tools: EvalCandidateTools, Timeout: req.CandidateTimeout, Prompt: "ROLE: candidate\n" +
				"You are working in a git worktree of this project. Use the skill " + name + " to do the task below. When you are done, reply with a short summary of what you did.\n\n## Task\n\n" + task})
		}(i, wt)
	}
	wg.Wait()
	for i, wt := range dirs {
		if results[i].result.Status == AgentFailed {
			return nil, fmt.Errorf("candidate %d could not run: %s", i+1, results[i].result.Reason)
		}
		diff, err := worktreeDiff(ctx, wt)
		if err != nil {
			return nil, err
		}
		results[i].diff = diff
	}
	return results, nil
}

// installEvalSkill copies the skill folder into the worktree's project
// skills, with SKILL.md replaced by the version under test.
func installEvalSkill(source, name string, skill []byte, worktree string) error {
	target := filepath.Join(worktree, ".claude", "skills", name)
	err := filepath.WalkDir(source, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(source, p)
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(target, rel), 0o755)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(target, rel), content, 0o644)
	})
	if err != nil {
		return fmt.Errorf("install the skill in %s: %w", worktree, err)
	}
	return os.WriteFile(filepath.Join(target, "SKILL.md"), skill, 0o644)
}

const maxEvalDiff = 20000

func worktreeDiff(ctx context.Context, wt string) (string, error) {
	if out, err := exec.CommandContext(ctx, "git", "-C", wt, "add", "-A").CombinedOutput(); err != nil {
		return "", fmt.Errorf("stage the work of %s: %v: %s", wt, err, strings.TrimSpace(string(out)))
	}
	out, err := exec.CommandContext(ctx, "git", "-C", wt, "diff", "--cached", "HEAD", "--", ".", ":(exclude).claude/skills").Output()
	if err != nil {
		return "", fmt.Errorf("diff the work of %s: %v", wt, err)
	}
	diff := string(out)
	if len(diff) > maxEvalDiff {
		diff = diff[:maxEvalDiff] + "\n... (diff cut at 20000 bytes)"
	}
	return diff, nil
}

func evalFailures(v evalVerdict, criteria []evalCriterion, candidates int) []string {
	text := map[string]string{}
	for _, c := range criteria {
		text[c.ID] = c.Text
	}
	judged := map[int]bool{}
	var failures []string
	for _, c := range v.Candidates {
		judged[c.Candidate] = true
		seen := map[string]bool{}
		for _, r := range c.Criteria {
			seen[r.ID] = true
			if !r.Pass {
				failures = append(failures, fmt.Sprintf("Candidate %d, %s: %s — %s", c.Candidate, r.ID, text[r.ID], r.Why))
			}
		}
		for _, crit := range criteria {
			if !seen[crit.ID] {
				failures = append(failures, fmt.Sprintf("Candidate %d, %s: %s — the judge did not score it", c.Candidate, crit.ID, crit.Text))
			}
		}
	}
	for i := 1; i <= candidates; i++ {
		if !judged[i] {
			failures = append(failures, fmt.Sprintf("Candidate %d — the judge did not score it", i))
		}
	}
	return failures
}

// extractJSON takes the outermost JSON object from an agent's answer, which
// may wrap it in prose or a code fence.
func extractJSON(s string) string {
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}

func stripFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") {
		return s
	}
	_, body, _ := strings.Cut(trimmed, "\n")
	if i := strings.LastIndex(body, "```"); i >= 0 {
		body = body[:i]
	}
	return body
}
