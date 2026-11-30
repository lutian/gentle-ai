package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const cursorSessionContext = `This project has gentle-trust enabled. Do the work inside that loop and do not finish before it is done:
1. Run gentle-ai trust check and fix every line it prints.
2. Prove the change with gentle-ai trust run. Follow the trust-loop and trust-feedback-loop skills.
3. A playwright or android driver leaves a video and a screenshot. A text log is not evidence.
4. Run gentle-ai trust evidence for that run, then report the result.
5. A bug you had to fix becomes a skill, proven with gentle-ai trust eval. Inside Cursor that exam runs cursor-agent.
`

func runTrustSessionHook(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 3 || args[1] != "--agent" || args[2] != "cursor" {
		return fmt.Errorf("trust session-hook: --agent must be cursor")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, maxReviewStopHookPayloadBytes))
	if err != nil {
		return fmt.Errorf("trust session-hook: read hook payload: %w", err)
	}
	var payload trustStopHookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("trust session-hook: decode hook payload: %w", err)
	}
	if payload.HookEventName != "sessionStart" && payload.HookEventName != "SessionStart" {
		return nil
	}
	if len(payload.WorkspaceRoots) == 0 || strings.TrimSpace(payload.WorkspaceRoots[0]) == "" {
		return nil
	}
	top, err := gitShowTopLevel(payload.WorkspaceRoots[0])
	if err != nil {
		return nil
	}
	cfg, found, err := trust.Load(top)
	if err != nil || !found || !cfg.Enabled {
		return nil
	}
	encoded, err := json.Marshal(map[string]string{"additional_context": cursorSessionContext})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}
