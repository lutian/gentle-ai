package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

func stopPayload(root, session string) string {
	encoded, _ := json.Marshal(map[string]any{"session_id": session, "cwd": root, "hook_event_name": "Stop", "stop_hook_active": true})
	return string(encoded)
}

func runStopHook(t *testing.T, agent, payload string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runTrustStopHook([]string{"stop-hook", "--agent", agent}, strings.NewReader(payload), &out)
	return out.String(), err
}

func TestTrustStopHookBlocksTheStopWhileTrustCheckFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	for _, agent := range []string{"claude-code", "codex"} {
		out, err := runStopHook(t, agent, stopPayload(root, "s-"+agent))
		if err != nil {
			t.Fatalf("%s: err = %v", agent, err)
		}
		var decision struct{ Decision, Reason string }
		if err := json.Unmarshal([]byte(out), &decision); err != nil {
			t.Fatalf("%s: stdout %q is not one JSON object: %v", agent, out, err)
		}
		if decision.Decision != "block" {
			t.Fatalf("%s: decision = %q", agent, decision.Decision)
		}
		for _, want := range []string{
			"gentle-trust: 'gentle-ai trust check --cwd " + root + "' still fails",
			"web/a.ts:1 no-code-comments:",
			"trust-loop",
		} {
			if !strings.Contains(decision.Reason, want) {
				t.Fatalf("%s: reason %q, want %q", agent, decision.Reason, want)
			}
		}
	}
}

func TestTrustStopHookIsSilentWhenTheCheckPassesOrTrustIsOff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clean := newTrustGitRoot(t)
	enableTrust(t, clean, "version: 1\nenabled: true\n")
	writeProjectFile(t, clean, "web/a.ts", "export const a = 1\n")
	off := newTrustGitRoot(t)
	writeProjectFile(t, off, "web/a.ts", "const a = 1 // why\n")
	outside := t.TempDir()

	for name, root := range map[string]string{"clean": clean, "trust off": off, "not a repository": outside} {
		out, err := runStopHook(t, "claude-code", stopPayload(root, "s1"))
		if err != nil || out != "" {
			t.Fatalf("%s: out %q, err %v; want silent", name, out, err)
		}
	}
	if out, err := runStopHook(t, "claude-code", `{"session_id":"s1","cwd":"`+clean+`","hook_event_name":"SessionStart"}`); err != nil || out != "" {
		t.Fatalf("SessionStart: out %q, err %v; want silent", out, err)
	}
}

func TestTrustStopHookLetsTheAgentStopForARealDecision(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := skillProject(t, fixBugsEval)
	writeProjectFile(t, root, "skills/fix-bugs/SKILL.md", skillV2)
	writeEvalRecord(t, root, trust.EvalNeedsDecision, skillV2)

	if out, err := runStopHook(t, "claude-code", stopPayload(root, "s1")); err != nil || out != "" {
		t.Fatalf("needs your decision: out %q, err %v; want silent", out, err)
	}

	writeEvalRecord(t, root, trust.EvalPaused, skillV2)
	if out, err := runStopHook(t, "claude-code", stopPayload(root, "s1")); err != nil || out != "" {
		t.Fatalf("paused by the usage limit: out %q, err %v; want silent", out, err)
	}
}

func TestTrustStopHookGivesUpAfterTheSameFailureThreeTimes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	for i := 1; i <= 3; i++ {
		if out, _ := runStopHook(t, "claude-code", stopPayload(root, "s1")); !strings.Contains(out, `"block"`) {
			t.Fatalf("stop %d: out %q, want a block", i, out)
		}
	}
	if out, err := runStopHook(t, "claude-code", stopPayload(root, "s1")); err != nil || out != "" {
		t.Fatalf("stop 4 with the same failure: out %q, err %v; want silent", out, err)
	}
	if out, _ := runStopHook(t, "claude-code", stopPayload(root, "s2")); !strings.Contains(out, `"block"`) {
		t.Fatalf("another session: out %q, want a block", out)
	}

	writeProjectFile(t, root, "web/b.ts", "const b = 1 // why\n")
	if out, _ := runStopHook(t, "claude-code", stopPayload(root, "s1")); !strings.Contains(out, `"block"`) {
		t.Fatalf("a different failure: out %q, want a block again", out)
	}
}

func cursorStopPayload(root, conversation, status, event string) string {
	encoded, _ := json.Marshal(map[string]any{
		"conversation_id": conversation,
		"hook_event_name": event,
		"workspace_roots": []string{root},
		"status":          status,
		"loop_count":      0,
	})
	return string(encoded)
}

func TestTrustStopHookFollowsUpOnCursorWhenTheCheckFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")

	for _, event := range []string{"stop", "Stop"} {
		out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-"+event, "completed", event))
		if err != nil {
			t.Fatalf("%s: err = %v", event, err)
		}
		var follow struct {
			Followup string `json:"followup_message"`
		}
		if err := json.Unmarshal([]byte(out), &follow); err != nil {
			t.Fatalf("%s: stdout %q is not one JSON object: %v", event, out, err)
		}
		if strings.Contains(out, `"decision"`) || follow.Followup == "" {
			t.Fatalf("%s: stdout %q, want followup_message and no decision", event, out)
		}
		for _, want := range []string{
			"gentle-trust: 'gentle-ai trust check --cwd " + root + "' still fails",
			"web/a.ts:1 no-code-comments:",
			"trust-loop",
		} {
			if !strings.Contains(follow.Followup, want) {
				t.Fatalf("%s: followup %q, want %q", event, follow.Followup, want)
			}
		}
	}

	for i := 1; i <= 2; i++ {
		if out, _ := runStopHook(t, "cursor", cursorStopPayload(root, "conv-stop", "completed", "stop")); !strings.Contains(out, `"followup_message"`) {
			t.Fatalf("cursor stop %d: out %q, want a follow-up", i+1, out)
		}
	}
	if out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-stop", "completed", "stop")); err != nil || out != "" {
		t.Fatalf("cursor stop 4 with the same failure: out %q, err %v; want silent", out, err)
	}
}

func TestTrustStopHookIsSilentWhenCursorDidNotComplete(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	writeProjectFile(t, root, "web/a.ts", "const a = 1 // why\n")
	off := newTrustGitRoot(t)
	writeProjectFile(t, off, "web/a.ts", "const a = 1 // why\n")

	for _, status := range []string{"aborted", "error"} {
		out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-1", status, "stop"))
		if err != nil || out != "" {
			t.Fatalf("%s: out %q, err %v; want silent", status, out, err)
		}
	}
	empty, _ := json.Marshal(map[string]any{"conversation_id": "conv-1", "hook_event_name": "stop", "workspace_roots": []string{}, "status": "completed"})
	if out, err := runStopHook(t, "cursor", string(empty)); err != nil || out != "" {
		t.Fatalf("empty workspace: out %q, err %v; want silent", out, err)
	}
	if out, err := runStopHook(t, "cursor", cursorStopPayload(off, "conv-1", "completed", "stop")); err != nil || out != "" {
		t.Fatalf("trust off: out %q, err %v; want silent", out, err)
	}
}

const screenDriver = "version: 1\nenabled: true\ndrivers:\n  - name: web\n    kind: playwright\n    app: web\n    flow: web/e2e/a.spec.ts\n"

func TestTrustStopHookFollowsUpOnCursorUntilTheFlowIsRecorded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")

	out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-record", "completed", "stop"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"no video or screenshot",
		"A text log is not evidence.",
		"driver web (playwright) has no video or screenshot for this tree",
		"gentle-ai trust run --cwd " + root,
		"gentle-ai trust evidence --cwd " + root,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("followup %q, want %q", out, want)
		}
	}
	if strings.Contains(out, `"decision"`) {
		t.Fatalf("cursor stdout %q, want followup_message only", out)
	}
	if claude, err := runStopHook(t, "claude-code", stopPayload(root, "s-record")); err != nil || claude != "" {
		t.Fatalf("claude stays on trust check: out %q, err %v", claude, err)
	}

	for i := 0; i < 2; i++ {
		if again, _ := runStopHook(t, "cursor", cursorStopPayload(root, "conv-record", "completed", "stop")); !strings.Contains(again, "no video or screenshot") {
			t.Fatalf("follow-up %d: %q", i+2, again)
		}
	}
	if last, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-record", "completed", "stop")); err != nil || last != "" {
		t.Fatalf("fourth follow-up: out %q, err %v; want silent", last, err)
	}
}

func TestTrustStopHookIsSilentOnCursorWhenTheRunRecordedTheTree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	head := commitAll(t, root, "record the flow")
	state := gitRun(t, root, "rev-parse", "--git-path", "gentle-ai/trust")
	if !filepath.IsAbs(state) {
		state = filepath.Join(root, state)
	}
	dir := filepath.Join(state, "runs", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(dir, "video.webm")
	shot := filepath.Join(dir, "screen.png")
	report := `{
  "schema": "gentle-ai.trust-run/v1",
  "feature": "checkout",
  "commit": "` + head + `",
  "dirty": false,
  "passed": true,
  "artifacts": "` + dir + `",
  "results": [{
    "name": "web",
    "kind": "playwright",
    "passed": true,
    "artifacts": ["` + video + `", "` + shot + `"],
    "seconds": 1
  }]
}
`
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(state, "evidence", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidence, "EVIDENCE.md"), []byte("Commit `"+head+"`.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-done", "completed", "stop")); err != nil || out != "" {
		t.Fatalf("recorded tree: out %q, err %v; want silent", out, err)
	}
}

func TestTrustStopHookFollowsUpOnCursorWhenEvidenceIsMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newTrustGitRoot(t)
	enableTrust(t, root, screenDriver)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	head := commitAll(t, root, "record the flow")
	state := gitRun(t, root, "rev-parse", "--git-path", "gentle-ai/trust")
	if !filepath.IsAbs(state) {
		state = filepath.Join(root, state)
	}
	dir := filepath.Join(state, "runs", "checkout", "20260101T000000.000000000Z")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	report := `{
  "schema": "gentle-ai.trust-run/v1",
  "feature": "checkout",
  "commit": "` + head + `",
  "dirty": false,
  "passed": true,
  "artifacts": "` + dir + `",
  "results": [{
    "name": "web",
    "kind": "playwright",
    "passed": true,
    "artifacts": ["` + filepath.Join(dir, "video.webm") + `"],
    "seconds": 1
  }]
}
`
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runStopHook(t, "cursor", cursorStopPayload(root, "conv-evidence", "completed", "stop"))
	if err != nil || !strings.Contains(out, "trust evidence is missing") || !strings.Contains(out, "feature checkout has no trust evidence") {
		t.Fatalf("out %q, err %v", out, err)
	}
	if claude, err := runStopHook(t, "claude-code", stopPayload(root, "s-evidence")); err != nil || claude != "" {
		t.Fatalf("claude stays on trust check: out %q, err %v", claude, err)
	}
}

func TestTrustSessionHookTellsCursorTheLoopWhenTrustIsOn(t *testing.T) {
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\n")
	var out bytes.Buffer
	err := runTrustSessionHook([]string{"session-hook", "--agent", "cursor"}, strings.NewReader(cursorStopPayload(root, "conv-open", "completed", "sessionStart")), &out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Context string `json:"additional_context"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout %q: %v", out.String(), err)
	}
	for _, want := range []string{"gentle-trust enabled", "trust run", "video and a screenshot", "text log is not evidence", "trust evidence", "trust eval", "cursor-agent"} {
		if !strings.Contains(got.Context, want) {
			t.Fatalf("context %q, want %q", got.Context, want)
		}
	}

	off := newTrustGitRoot(t)
	out.Reset()
	if err := runTrustSessionHook([]string{"session-hook", "--agent", "cursor"}, strings.NewReader(cursorStopPayload(off, "conv-off", "completed", "sessionStart")), &out); err != nil || out.Len() != 0 {
		t.Fatalf("trust off: out %q, err %v", out.String(), err)
	}
	out.Reset()
	if err := runTrustSessionHook([]string{"session-hook", "--agent", "cursor"}, strings.NewReader(cursorStopPayload(root, "conv-stop", "completed", "stop")), &out); err != nil || out.Len() != 0 {
		t.Fatalf("stop event: out %q, err %v", out.String(), err)
	}
}

func TestTrustStopHookRejectsAnUnknownAgent(t *testing.T) {
	if _, err := runStopHook(t, "opencode", stopPayload(t.TempDir(), "s1")); err == nil || !strings.Contains(err.Error(), "--agent must be claude-code, codex, or cursor") {
		t.Fatalf("err = %v", err)
	}
}
