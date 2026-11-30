package trust

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// CursorRunner runs cursor-agent headless (`agent --print`). The exam is the
// same one ClaudeRunner runs. A tool-free run (a judge) is read-only; a run
// with tools may edit the worktree.
type CursorRunner struct {
	LookPath func(string) (string, error)
	Command  func(ctx context.Context, name string, args ...string) *exec.Cmd
}

// NewCursorRunner returns a runner that finds agent on PATH.
func NewCursorRunner() *CursorRunner {
	return &CursorRunner{LookPath: exec.LookPath, Command: exec.CommandContext}
}

// Run runs the prompt and classifies the outcome.
func (r *CursorRunner) Run(ctx context.Context, run AgentRun) AgentResult {
	bin, err := r.LookPath("agent")
	if err != nil {
		return AgentResult{Status: AgentFailed, Reason: "cursor-agent is not installed or not on PATH: " + err.Error()}
	}
	args := []string{"--print", "--output-format", "json", "--trust", "--workspace", run.Dir}
	if len(run.Tools) == 0 {
		args = append(args, "--mode", "ask")
	} else {
		args = append(args, "--force")
	}
	if run.Model != "" {
		args = append(args, "--model", run.Model)
	}
	args = append(args, run.Prompt)
	parent := ctx
	if run.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, run.Timeout)
		defer cancel()
	}
	cmd := r.Command(ctx, bin, args...)
	cmd.Dir = run.Dir
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		if run.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
			return AgentResult{Status: AgentFailed, Reason: fmt.Sprintf("cursor-agent did not finish within %s", run.Timeout)}
		}
		return AgentResult{Status: AgentFailed, Reason: "cursor-agent stopped: " + ctx.Err().Error()}
	}
	var reply struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &reply); err != nil {
		reason := firstLine(stderr.String())
		if reason == "" {
			reason = firstLine(stdout.String())
		}
		if runErr != nil {
			reason = strings.TrimSpace(reason + " (" + runErr.Error() + ")")
		}
		if usageLimitPattern.MatchString(reason) {
			return AgentResult{Status: AgentLimited, Reason: reason}
		}
		return AgentResult{Status: AgentFailed, Reason: "cursor-agent printed no result: " + reason}
	}
	if reply.IsError || runErr != nil {
		reason := strings.TrimSpace(reply.Result)
		if reason == "" && runErr != nil {
			reason = runErr.Error()
		}
		status := AgentFailed
		if usageLimitPattern.MatchString(reason) {
			status = AgentLimited
		}
		return AgentResult{Status: status, Reason: reason}
	}
	return AgentResult{Status: AgentDone, Output: reply.Result}
}
