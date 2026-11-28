package trust

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeClaude writes a claude stand-in that records its arguments, stdin and
// working directory, then prints the given JSON and exits with code.
func fakeClaude(t *testing.T, output string, code int) (*ClaudeRunner, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + ".args\ncat > " + record + ".stdin\npwd > " + record + ".pwd\ncat <<'JSON'\n" + output + "\nJSON\nexit " + string(rune('0'+code)) + "\n"
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := NewClaudeRunner()
	runner.LookPath = func(string) (string, error) { return bin, nil }
	return runner, record
}

func recorded(t *testing.T, record, suffix string) string {
	t.Helper()
	content, err := os.ReadFile(record + "." + suffix)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(content))
}

func TestClaudeRunnerRunsThePromptInTheDirectoryWithTheRoleTools(t *testing.T) {
	runner, record := fakeClaude(t, `{"type":"result","subtype":"success","is_error":false,"result":"exam ready","total_cost_usd":0.01}`, 0)
	work := t.TempDir()

	result := runner.Run(context.Background(), AgentRun{Dir: work, Prompt: "write the exam", Tools: []string{"Read", "Write"}, Model: "sonnet", Timeout: time.Minute})

	if result.Status != AgentDone || result.Output != "exam ready" {
		t.Fatalf("result = %#v", result)
	}
	if got := recorded(t, record, "stdin"); got != "write the exam" {
		t.Fatalf("stdin = %q", got)
	}
	if got, _ := filepath.EvalSymlinks(recorded(t, record, "pwd")); got != mustEval(t, work) {
		t.Fatalf("dir = %q, want %q", got, work)
	}
	args := strings.Split(recorded(t, record, "args"), "\n")
	want := []string{"--print", "--output-format", "json", "--no-session-persistence", "--setting-sources", "project", "--permission-mode", "dontAsk", "--tools", "Read,Write", "--allowedTools", "Read,Write", "--model", "sonnet"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("args = %q, want %q", args, want)
	}
}

func TestClaudeRunnerGivesAToolFreeRunNoTools(t *testing.T) {
	runner, record := fakeClaude(t, `{"type":"result","is_error":false,"result":"8/10"}`, 0)

	runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "judge"})

	raw, err := os.ReadFile(record + ".args")
	if err != nil {
		t.Fatal(err)
	}
	args := string(raw)
	if !strings.HasSuffix(args, "--tools\n\n") || strings.Contains(args, "--allowedTools") || strings.Contains(args, "--model") {
		t.Fatalf("args = %q, want --tools \"\" and no allowed tools or model", args)
	}
}

func TestClaudeRunnerTellsAUsageLimitFromAFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		output string
		code   int
		status AgentStatus
		reason string
	}{
		"limit message": {`{"type":"result","is_error":true,"result":"You've hit your 5-hour limit · resets 1:50am"}`, 1, AgentLimited, "You've hit your 5-hour limit · resets 1:50am"},
		"429":           {`{"type":"result","is_error":true,"api_error_status":429,"result":"API Error: Request rejected (429)"}`, 1, AgentLimited, "API Error: Request rejected (429)"},
		"error result":  {`{"type":"result","is_error":true,"result":"Not logged in · Please run /login"}`, 1, AgentFailed, "Not logged in · Please run /login"},
		"not json":      {`Not logged in`, 1, AgentFailed, "Not logged in"},
	} {
		runner, _ := fakeClaude(t, tc.output, tc.code)
		result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"})
		if result.Status != tc.status || !strings.Contains(result.Reason, tc.reason) {
			t.Fatalf("%s: result = %#v, want %s with %q", name, result, tc.status, tc.reason)
		}
	}
}

func TestClaudeRunnerFailsWhenClaudeIsMissingOrTimesOut(t *testing.T) {
	runner := NewClaudeRunner()
	runner.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"}); result.Status != AgentFailed || !strings.Contains(result.Reason, "claude is not installed") {
		t.Fatalf("missing: result = %#v", result)
	}

	slow, _ := fakeClaude(t, `{}`, 0)
	bin, _ := slow.LookPath("claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	result := slow.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x", Timeout: 200 * time.Millisecond})
	if result.Status != AgentFailed || !strings.Contains(result.Reason, "did not finish within 200ms") {
		t.Fatalf("timeout: result = %#v", result)
	}
}

func TestWorktreesAreAddedDetachedAndRemoved(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	dir := filepath.Join(t.TempDir(), "candidate-1")

	if err := AddWorktree(context.Background(), repo, dir, "HEAD"); err != nil {
		t.Fatalf("AddWorktree error = %v", err)
	}
	if out, _ := exec.Command("git", "-C", dir, "branch", "--show-current").Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("worktree is on branch %q, want detached", out)
	}
	if err := RemoveWorktree(context.Background(), repo, dir); err != nil {
		t.Fatalf("RemoveWorktree error = %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("worktree folder still there: %v", err)
	}
}

func mustEval(t *testing.T, dir string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// TestClaudeRunnerAgainstTheRealClaude spends a little usage, so it runs only
// with GENTLE_TRUST_REAL_CLAUDE=1.
func TestClaudeRunnerAgainstTheRealClaude(t *testing.T) {
	if os.Getenv("GENTLE_TRUST_REAL_CLAUDE") != "1" {
		t.Skip("set GENTLE_TRUST_REAL_CLAUDE=1 to run against the installed claude")
	}
	work := t.TempDir()

	result := NewClaudeRunner().Run(context.Background(), AgentRun{Dir: work, Prompt: "Create a file named hello.txt in the current directory whose whole content is: hi", Tools: []string{"Write"}, Model: "haiku", Timeout: 3 * time.Minute})

	content, err := os.ReadFile(filepath.Join(work, "hello.txt"))
	if result.Status != AgentDone || err != nil || strings.TrimSpace(string(content)) != "hi" {
		t.Fatalf("result = %#v, file %q, err %v", result, content, err)
	}
}

func TestClaudeRunnerKeepsAServiceRateLimitAFailure(t *testing.T) {
	runner, _ := fakeClaude(t, `{"type":"result","is_error":true,"result":"The payments API returned its rate limit error, so the test failed"}`, 1)

	if result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"}); result.Status != AgentFailed {
		t.Fatalf("result = %#v, want a failure, not a usage limit", result)
	}
}

func TestClaudeRunnerNamesAStopFromTheCaller(t *testing.T) {
	slow, _ := fakeClaude(t, `{}`, 0)
	bin, _ := slow.LookPath("claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	result := slow.Run(ctx, AgentRun{Dir: t.TempDir(), Prompt: "x"})

	if result.Status != AgentFailed || result.Reason != "claude stopped: context deadline exceeded" {
		t.Fatalf("result = %#v", result)
	}
}

func TestAddWorktreeRefusesARefThatLooksLikeAnOption(t *testing.T) {
	if err := AddWorktree(context.Background(), t.TempDir(), filepath.Join(t.TempDir(), "wt"), "--orphan"); err == nil || !strings.Contains(err.Error(), "ref --orphan must not start with -") {
		t.Fatalf("err = %v", err)
	}
}

func TestClaudeRunnerRecognizesEveryAccountLimitWording(t *testing.T) {
	for _, message := range []string{
		"5-hour limit reached ∙ resets 5am",
		"Opus weekly limit reached",
		"You’ve hit your limit · resets 3pm",
		"Claude AI usage limit reached|1764300000",
	} {
		runner, _ := fakeClaude(t, `{"type":"result","is_error":true,"result":"`+message+`"}`, 1)
		if result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"}); result.Status != AgentLimited {
			t.Fatalf("%q: result = %#v, want limited", message, result)
		}
	}
}

func TestAddWorktreeNamesTheArgumentItRefuses(t *testing.T) {
	if err := AddWorktree(context.Background(), t.TempDir(), "-wt", "HEAD"); err == nil || !strings.Contains(err.Error(), "folder -wt must not start with -") {
		t.Fatalf("err = %v", err)
	}
}
