package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

// trustStopHookTimeout bounds one `gentle-ai trust check` run inside the
// Stop hook, in seconds.
const trustStopHookTimeout = 180

// InstallTrustStopHook adds the synchronous Stop hook that keeps an agent in
// gentle-trust's loop while `gentle-ai trust check` fails. Claude Code and
// Codex block the stop; Cursor submits a follow-up from hooks.json. Every
// other agent is a no-op.
func InstallTrustStopHook(homeDir string, adapter agents.Adapter) (Result, error) {
	if adapter.Agent() == model.AgentCursor {
		return installCursorTrustStopHook(homeDir, adapter)
	}
	var path string
	switch adapter.Agent() {
	case model.AgentClaudeCode:
		path = adapter.SettingsPath(homeDir)
	case model.AgentCodex:
		if err := system.ValidateCodexHome(homeDir); err != nil {
			return Result{}, err
		}
		path = filepath.Join(adapter.GlobalConfigDir(homeDir), "hooks.json")
	default:
		return Result{}, nil
	}
	if path == "" {
		return Result{}, nil
	}
	var data []byte
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	if err == nil {
		if !info.Mode().IsRegular() {
			return Result{}, fmt.Errorf("hook settings %q is not a regular file", path)
		}
		if data, err = os.ReadFile(path); err != nil {
			return Result{}, err
		}
	}
	root, err := decodeHookSettings(data)
	if err != nil {
		return Result{}, fmt.Errorf("parse hook settings %q: %w", path, err)
	}
	raw, exists := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if exists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks shape: want object", path)
	}
	if hooks == nil {
		hooks = map[string]any{}
	}
	command := fmt.Sprintf("gentle-ai trust stop-hook --agent %s", adapter.Agent())
	rawStop, stopExists := hooks["Stop"]
	stop, ok := rawStop.([]any)
	if stopExists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks.Stop shape: want array", path)
	}
	if claudeHookListContains(stop, command) {
		return Result{Files: []string{path}}, nil
	}
	entry := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": trustStopHookTimeout}}}
	if adapter.Agent() == model.AgentClaudeCode {
		entry["matcher"] = ""
	}
	hooks["Stop"] = append(stop, entry)
	out, err := encodeHookSettings(data, root, hooks)
	if err != nil {
		return Result{}, fmt.Errorf("rewrite hook settings %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Result{}, err
	}
	wr, err := filemerge.WriteFileAtomic(path, out, 0o644)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: wr.Changed, Files: []string{path}}, nil
}

// installCursorTrustStopHook appends one flat stop command to Cursor's
// hooks.json. loop_limit is null so Cursor does not cap a new failure; the
// command's own three-repeat cap is the bound.
func installCursorTrustStopHook(homeDir string, adapter agents.Adapter) (Result, error) {
	path := filepath.Join(adapter.GlobalConfigDir(homeDir), "hooks.json")
	var data []byte
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	if err == nil {
		if !info.Mode().IsRegular() {
			return Result{}, fmt.Errorf("hook settings %q is not a regular file", path)
		}
		if data, err = os.ReadFile(path); err != nil {
			return Result{}, err
		}
	}
	root, err := decodeHookSettings(data)
	if err != nil {
		return Result{}, fmt.Errorf("parse hook settings %q: %w", path, err)
	}
	raw, exists := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if exists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks shape: want object", path)
	}
	if hooks == nil {
		hooks = map[string]any{}
	}
	command := fmt.Sprintf("gentle-ai trust stop-hook --agent %s", adapter.Agent())
	rawStop, stopExists := hooks["stop"]
	stop, ok := rawStop.([]any)
	if stopExists && !ok {
		return Result{}, fmt.Errorf("hook settings %q has unsupported hooks.stop shape: want array", path)
	}
	if cursorStopListContains(stop, command) {
		return Result{Files: []string{path}}, nil
	}
	if _, ok := root["version"]; !ok {
		root["version"] = 1
	}
	stop = append(stop, map[string]any{
		"command":    command,
		"timeout":    trustStopHookTimeout,
		"loop_limit": nil,
	})
	hooks["stop"] = stop
	out, err := encodeHookSettings(data, root, hooks)
	if err != nil {
		return Result{}, fmt.Errorf("rewrite hook settings %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Result{}, err
	}
	wr, err := filemerge.WriteFileAtomic(path, out, 0o644)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: wr.Changed, Files: []string{path}}, nil
}

func cursorStopListContains(stop []any, command string) bool {
	for _, raw := range stop {
		entry, ok := raw.(map[string]any)
		if ok && entry["command"] == command {
			return true
		}
	}
	return false
}
