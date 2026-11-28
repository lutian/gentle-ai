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
)

const trustStopHookStateSchema = "gentle-ai.trust-stop-hook/v1"

// trustStopHookMaxRepeats is how many times one session is sent back to the
// same unchanged failure before the hook lets the agent stop and report it.
const trustStopHookMaxRepeats = 3

type trustStopHookPayload struct {
	SessionID      string `json:"session_id"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	StopHookActive bool   `json:"stop_hook_active"`
}

type trustStopHookState struct {
	Schema  string `json:"schema"`
	Failure string `json:"failure"`
	Repeats int    `json:"repeats"`
}

// runTrustStopHook is the Stop hook of gentle-trust's loop: while the
// project's `gentle-ai trust check` fails with a block an agent can fix, it
// prints one {"decision":"block"} object whose reason lists the blocks, so
// the agent goes on instead of stopping. It is silent when trust is off, the
// check passes, every block needs a person (a needs-your-decision eval or a
// usage-limit pause), or the same failure came back three times in a row.
func runTrustStopHook(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--agent" || (args[2] != "claude-code" && args[2] != "codex") {
		// refusal:by-design operator-knowledge: only the installer knows which runtime runs the hook; install writes the exact command.
		return fmt.Errorf("trust stop-hook: --agent must be claude-code or codex")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxReviewStopHookPayloadBytes))
	if err != nil {
		return fmt.Errorf("trust stop-hook: read hook payload: %w", err)
	}
	var payload trustStopHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("trust stop-hook: decode hook payload: %w", err)
	}
	if payload.HookEventName != "Stop" || strings.TrimSpace(payload.Cwd) == "" {
		return nil
	}
	top, err := gitShowTopLevel(payload.Cwd)
	if err != nil {
		return nil
	}
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		return nil
	}

	var out bytes.Buffer
	checkErr := runTrustCheck(root, trustOptions{}, &out)
	statePath, persist := trustStopHookStatePath(payload.SessionID)
	if checkErr == nil {
		if persist {
			_ = os.Remove(statePath)
		}
		return nil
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
			return nil
		}
		blocks = []string{checkErr.Error()}
	}

	failure := sha256.Sum256([]byte(strings.Join(blocks, "\n")))
	if !persist {
		if payload.StopHookActive {
			return nil
		}
	} else {
		state := readTrustStopHookState(statePath)
		if state.Failure == hex.EncodeToString(failure[:]) {
			state.Repeats++
		} else {
			state = trustStopHookState{Failure: hex.EncodeToString(failure[:]), Repeats: 1}
		}
		if state.Repeats > trustStopHookMaxRepeats {
			return nil
		}
		state.Schema = trustStopHookStateSchema
		if err := writeTrustStopHookState(statePath, state); err != nil {
			return err
		}
	}

	reason := fmt.Sprintf("gentle-trust: 'gentle-ai trust check --cwd %s' still fails. Do not stop yet: fix every line below with the command it gives (follow the trust-loop skill), rerun the check, and finish only when it passes or a line says needs your decision.\n\n%s", root, strings.Join(blocks, "\n"))
	encoded, err := json.Marshal(map[string]string{"decision": "block", "reason": reason})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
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
