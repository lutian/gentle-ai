package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agenthooks"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const trustStopHookStateSchema = "gentle-ai.trust-stop-hook/v1"

// trustStopHookMaxRepeats is how many times one session is sent back to the
// same unchanged failure before the hook lets the agent stop and report it.
const trustStopHookMaxRepeats = 3

type trustStopHookPayload struct {
	SessionID      string   `json:"session_id"`
	ConversationID string   `json:"conversation_id"`
	Cwd            string   `json:"cwd"`
	WorkspaceRoots []string `json:"workspace_roots"`
	HookEventName  string   `json:"hook_event_name"`
	StopHookActive bool     `json:"stop_hook_active"`
	Status         string   `json:"status"`
	LoopCount      int      `json:"loop_count"`
}

type trustStopHookState struct {
	Schema  string `json:"schema"`
	Failure string `json:"failure"`
	Repeats int    `json:"repeats"`
}

// runTrustStopHook is the Stop hook of gentle-trust's loop: while the
// project's `gentle-ai trust check` fails with a block an agent can fix, it
// tells the agent to go on. Claude Code and Codex print one
// {"decision":"block"} object. Cursor prints {"followup_message"} and only
// after a completed run. It is silent when trust is off, the check passes,
// every block needs a person (a needs-your-decision eval or a usage-limit
// pause), or the same failure came back three times in a row.
func runTrustStopHook(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--agent" || !knownTrustStopHookAgent(args[2]) {
		// refusal:by-design operator-knowledge: only the installer knows which runtime runs the hook; install writes the exact command.
		return fmt.Errorf("trust stop-hook: --agent must be claude-code, codex, or cursor")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxReviewStopHookPayloadBytes))
	if err != nil {
		return fmt.Errorf("trust stop-hook: read hook payload: %w", err)
	}
	var payload trustStopHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("trust stop-hook: decode hook payload: %w", err)
	}
	if args[2] == "cursor" {
		return runCursorTrustStopHook(payload, stdout)
	}
	if payload.HookEventName != "Stop" || strings.TrimSpace(payload.Cwd) == "" {
		return nil
	}
	reason, err := trustStopHookReason(payload.Cwd, payload.SessionID, payload.StopHookActive)
	if err != nil || reason == "" {
		return err
	}
	encoded, err := json.Marshal(map[string]string{"decision": "block", "reason": reason})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}

func knownTrustStopHookAgent(agent string) bool {
	return agent == "claude-code" || agent == "codex" || agent == "cursor"
}

// runCursorTrustStopHook follows Cursor's stop hook: a follow-up is submitted
// only when the run completed. Aborted and errored runs stay silent.
func runCursorTrustStopHook(payload trustStopHookPayload, stdout io.Writer) error {
	if (payload.HookEventName != "stop" && payload.HookEventName != "Stop") || payload.Status != "completed" {
		return nil
	}
	if len(payload.WorkspaceRoots) == 0 || strings.TrimSpace(payload.WorkspaceRoots[0]) == "" {
		return nil
	}
	root := payload.WorkspaceRoots[0]
	sessionID := payload.ConversationID
	looping := payload.LoopCount > 0
	reason, err := trustStopHookReason(root, sessionID, looping)
	if err != nil {
		return err
	}
	if reason == "" {
		reason, err = cursorDeliveryGap(root, sessionID, looping)
	}
	if err != nil || reason == "" {
		return err
	}
	encoded, err := json.Marshal(map[string]string{"followup_message": reason})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}

// trustStopHookReason returns the text that sends the agent back into the
// loop, or empty when the hook must stay silent.
func trustStopHookReason(cwd, sessionID string, stopHookActive bool) (string, error) {
	top, err := gitShowTopLevel(cwd)
	if err != nil {
		return "", nil
	}
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", nil
	}

	var out bytes.Buffer
	checkErr := runTrustCheck(root, trustOptions{}, &out)
	statePath, persist := trustStopHookStatePath(sessionID)
	if checkErr == nil {
		if persist {
			_ = os.Remove(statePath)
		}
		return "", nil
	}

	var blocks []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" || strings.Contains(line, "needs your decision") || strings.Contains(line, "paused by the usage limit") {
			continue
		}
		blocks = append(blocks, line)
	}
	if len(blocks) == 0 {
		if strings.TrimSpace(out.String()) != "" {
			return "", nil
		}
		blocks = []string{checkErr.Error()}
	}

	reason := fmt.Sprintf("gentle-trust: 'gentle-ai trust check --cwd %s' still fails. Do not stop yet: fix every line below with the command it gives (follow the trust-loop skill), rerun the check, and finish only when it passes or a line says needs your decision.\n\n%s", root, strings.Join(blocks, "\n"))
	return trustStopHookHold(stopHookActive, persist, statePath, reason)
}

// cursorDeliveryGap holds a Cursor agent in the loop after trust check
// passes, until the drivers have a passing run for this tree, screen drivers
// have a video or screenshot, and a clean tree has trust evidence. Claude
// Code and Codex stay on trust check alone.
func cursorDeliveryGap(cwd, sessionID string, stopHookActive bool) (string, error) {
	top, err := gitShowTopLevel(cwd)
	if err != nil {
		return "", nil
	}
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", nil
	}
	cfg, found, err := trust.Load(root)
	if err != nil || !found || !cfg.Enabled {
		return "", nil
	}
	if len(cfg.Drivers) == 0 {
		return "", nil
	}
	var screen []trust.DriverSpec
	for _, spec := range cfg.Drivers {
		if trust.NeedsRecording(spec.Kind) {
			screen = append(screen, spec)
		}
	}
	head, _ := gitOutput(root, "rev-parse", "HEAD")
	head = strings.TrimSpace(head)
	status, statusErr := gitOutput(root, "status", "--porcelain")
	dirty := statusErr != nil || strings.TrimSpace(status) != ""
	statePath, persist := trustStopHookStatePath(sessionID + "-delivery")
	covering := cursorCoveringFeatures(root, head, dirty, screen)
	if len(covering) > 0 && !dirty && cursorEvidenceCovers(root, covering, head) {
		if persist {
			_ = os.Remove(statePath)
		}
		return "", nil
	}
	var reason string
	if len(covering) == 0 {
		var missing []string
		for _, spec := range cfg.Drivers {
			if trust.NeedsRecording(spec.Kind) {
				missing = append(missing, fmt.Sprintf("driver %s (%s) has no video or screenshot for this tree", spec.Name, spec.Kind))
			} else {
				missing = append(missing, fmt.Sprintf("driver %s (%s) has no passing trust run for this tree", spec.Name, spec.Kind))
			}
		}
		reason = fmt.Sprintf("gentle-trust: this tree has no passing trust run. Do not stop. Follow the trust-loop and trust-feedback-loop skills. Run 'gentle-ai trust run --cwd %s --feature <name>' until it passes. A playwright or android driver leaves a video and a screenshot. A text log is not evidence. Then run 'gentle-ai trust evidence --cwd %s --feature <name> --spec <spec-file> --risk \"<summary>\"'.\n\n%s", root, root, strings.Join(missing, "\n"))
	} else if dirty {
		reason = fmt.Sprintf("gentle-trust: the trust run recorded uncommitted changes. Commit them, rerun 'gentle-ai trust run --cwd %s --feature <name>' on that commit, then 'gentle-ai trust evidence --cwd %s --feature <name> --spec <spec-file> --risk \"<summary>\"'. A text log is not evidence.", root, root)
	} else {
		var missing []string
		for _, feature := range covering {
			if !evidenceCoversFeature(root, feature, head) {
				missing = append(missing, fmt.Sprintf("feature %s has no trust evidence for %s", feature, head))
			}
		}
		reason = fmt.Sprintf("gentle-trust: the trust run passed and trust evidence is missing. Do not stop. Run 'gentle-ai trust evidence --cwd %s --feature <name> --spec <spec-file> --risk \"<summary>\"'.\n\n%s", root, strings.Join(missing, "\n"))
	}
	return trustStopHookHold(stopHookActive, persist, statePath, reason)
}

func cursorCoveringFeatures(root, head string, dirty bool, screen []trust.DriverSpec) []string {
	state, err := trustStateDir(root)
	if err != nil {
		return nil
	}
	features, err := os.ReadDir(filepath.Join(state, "runs"))
	if err != nil {
		return nil
	}
	var covering []string
	for _, feature := range features {
		if !feature.IsDir() {
			continue
		}
		report, _, err := latestTrustRun(root, feature.Name())
		if err != nil || report.Schema == "" {
			continue
		}
		if report.Passed && !report.Interrupted && report.Commit == head && report.Dirty == dirty && screenRecorded(report, screen) {
			covering = append(covering, feature.Name())
		}
	}
	return covering
}

func cursorEvidenceCovers(root string, features []string, commit string) bool {
	for _, feature := range features {
		if !evidenceCoversFeature(root, feature, commit) {
			return false
		}
	}
	return true
}

func evidenceCoversFeature(root, feature, commit string) bool {
	if commit == "" {
		return false
	}
	state, err := trustStateDir(root)
	if err != nil {
		return false
	}
	found := false
	_ = filepath.WalkDir(filepath.Join(state, "evidence", feature), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() != "EVIDENCE.md" {
			return nil
		}
		content, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(content), commit) {
			found = true
			return os.ErrExist
		}
		return nil
	})
	return found
}

func screenRecorded(report trustRunReport, screen []trust.DriverSpec) bool {
	got := map[string]trust.DriverResult{}
	for _, result := range report.Results {
		got[result.Name] = result
	}
	for _, spec := range screen {
		result, ok := got[spec.Name]
		if !ok || !result.Passed || len(trustRecordings(result)) == 0 {
			return false
		}
	}
	return true
}

// trustStopHookHold repeats one reason at most trustStopHookMaxRepeats times
// per session, then lets the agent stop and report it.
func trustStopHookHold(stopHookActive, persist bool, statePath, reason string) (string, error) {
	failure := sha256.Sum256([]byte(reason))
	if !persist {
		if stopHookActive {
			return "", nil
		}
		return reason, nil
	}
	state := readTrustStopHookState(statePath)
	sum := hex.EncodeToString(failure[:])
	if state.Failure == sum {
		state.Repeats++
	} else {
		state = trustStopHookState{Failure: sum, Repeats: 1}
	}
	if state.Repeats > trustStopHookMaxRepeats {
		return "", nil
	}
	state.Schema = trustStopHookStateSchema
	if err := writeTrustStopHookState(statePath, state); err != nil {
		return "", err
	}
	return reason, nil
}

func trustStopHookStatePath(sessionID string) (string, bool) {
	if !reviewStopHookSessionIDPattern.MatchString(sessionID) {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".gentle-ai", "trust-stop-hook", "v1", sessionID+".json"), true
}

func readTrustStopHookState(path string) trustStopHookState {
	var state trustStopHookState
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &state) != nil || state.Schema != trustStopHookStateSchema {
		return trustStopHookState{}
	}
	return state
}

func writeTrustStopHookState(path string, state trustStopHookState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("trust stop-hook: %w", err)
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if _, err := filemerge.WriteFileAtomic(path, encoded, 0o644); err != nil {
		return fmt.Errorf("trust stop-hook: %w", err)
	}
	return nil
}

// installTrustStopHook adds the trust Stop hook with the trust-loop skill, so
// the agent that learns the loop is also held in it. Codex reads hooks only
// from its own home, so a workspace-scoped install skips it there.
func installTrustStopHook(homeDir, targetDir string, adapter agents.Adapter, skillIDs []model.SkillID) (agenthooks.Result, error) {
	selected := false
	for _, id := range skillIDs {
		selected = selected || id == model.SkillTrustLoop
	}
	if !selected || (adapter.Agent() == model.AgentCodex && filepath.Clean(targetDir) != filepath.Clean(homeDir)) {
		return agenthooks.Result{}, nil
	}
	return agenthooks.InstallTrustStopHook(targetDir, adapter)
}
