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

func fakeAgent(t *testing.T, output string, code int) (*CursorRunner, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake agent is a shell script")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + ".args\npwd > " + record + ".pwd\ncat <<'JSON'\n" + output + "\nJSON\nexit " + string(rune('0'+code)) + "\n"
	bin := filepath.Join(dir, "agent")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := NewCursorRunner()
	runner.LookPath = func(string) (string, error) { return bin, nil }
	return runner, record
}

func TestCursorRunnerRunsThePromptInTheWorktree(t *testing.T) {
	runner, record := fakeAgent(t, `{"type":"result","subtype":"success","is_error":false,"result":"exam ready"}`, 0)
	work := t.TempDir()

	result := runner.Run(context.Background(), AgentRun{Dir: work, Prompt: "write the exam", Tools: []string{"Read", "Write"}, Model: "composer", Timeout: time.Minute})

	if result.Status != AgentDone || result.Output != "exam ready" {
		t.Fatalf("result = %#v", result)
	}
	args := strings.Split(recorded(t, record, "args"), "\n")
	if got, _ := filepath.EvalSymlinks(recorded(t, record, "pwd")); got != mustEval(t, work) {
		t.Fatalf("dir = %q, want %q", got, work)
	}
	want := []string{"--print", "--output-format", "json", "--trust", "--workspace", work, "--force", "--model", "composer", "write the exam"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("args = %q, want %q", args, want)
	}
}

func TestCursorRunnerKeepsAJudgeReadOnly(t *testing.T) {
	runner, record := fakeAgent(t, `{"type":"result","is_error":false,"result":"8/10"}`, 0)

	runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "judge"})

	args := recorded(t, record, "args")
	if !strings.Contains(args, "--mode\nask\n") || strings.Contains(args, "--force") || strings.Contains(args, "--model") {
		t.Fatalf("args = %q, want --mode ask and no --force or --model", args)
	}
}

func TestCursorRunnerTellsAUsageLimitFromAFailure(t *testing.T) {
	runner, _ := fakeAgent(t, "You've hit your 5-hour limit", 1)
	result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"})
	if result.Status != AgentLimited || !strings.Contains(result.Reason, "5-hour limit") {
		t.Fatalf("limit: result = %#v", result)
	}

	failed, _ := fakeAgent(t, "Not logged in", 1)
	result = failed.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"})
	if result.Status != AgentFailed || !strings.Contains(result.Reason, "cursor-agent printed no result") {
		t.Fatalf("failure: result = %#v", result)
	}
}

func TestCursorRunnerFailsWhenAgentIsMissingOrTimesOut(t *testing.T) {
	runner := NewCursorRunner()
	runner.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if result := runner.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x"}); result.Status != AgentFailed || !strings.Contains(result.Reason, "cursor-agent is not installed") {
		t.Fatalf("missing: result = %#v", result)
	}

	slow, _ := fakeAgent(t, `{}`, 0)
	bin, _ := slow.LookPath("agent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	result := slow.Run(context.Background(), AgentRun{Dir: t.TempDir(), Prompt: "x", Timeout: 200 * time.Millisecond})
	if result.Status != AgentFailed || !strings.Contains(result.Reason, "did not finish within 200ms") {
		t.Fatalf("timeout: result = %#v", result)
	}
}
