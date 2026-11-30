package agenthooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func stopHooks(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Hooks map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	var hooks []map[string]any
	for _, entry := range root.Hooks["Stop"] {
		hooks = append(hooks, entry.Hooks...)
	}
	return hooks
}

func TestInstallTrustStopHookAddsASynchronousStopHook(t *testing.T) {
	for agent, command := range map[model.AgentID]string{
		model.AgentClaudeCode: "gentle-ai trust stop-hook --agent claude-code",
		model.AgentCodex:      "gentle-ai trust stop-hook --agent codex",
	} {
		home := t.TempDir()
		adapter, err := agents.NewAdapter(agent)
		if err != nil {
			t.Fatal(err)
		}
		first, err := InstallTrustStopHook(home, adapter)
		if err != nil || !first.Changed || len(first.Files) != 1 {
			t.Fatalf("%s: first = %+v, %v", agent, first, err)
		}
		hooks := stopHooks(t, first.Files[0])
		if len(hooks) != 1 || hooks[0]["type"] != "command" || hooks[0]["command"] != command || hooks[0]["async"] != nil || hooks[0]["timeout"] != float64(180) {
			t.Fatalf("%s: Stop hooks = %+v", agent, hooks)
		}
		before, _ := os.ReadFile(first.Files[0])
		second, err := InstallTrustStopHook(home, adapter)
		after, _ := os.ReadFile(first.Files[0])
		if err != nil || second.Changed || string(before) != string(after) {
			t.Fatalf("%s: second = %+v, %v; want unchanged", agent, second, err)
		}
	}
}

func TestInstallTrustStopHookKeepsTheOtherStopHooks(t *testing.T) {
	home := t.TempDir()
	adapter, err := agents.NewAdapter(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InstallRetainedClaudeHooks(home, adapter); err != nil {
		t.Fatal(err)
	}
	result, err := InstallTrustStopHook(home, adapter)
	if err != nil {
		t.Fatal(err)
	}
	commands := map[any]bool{}
	for _, hook := range stopHooks(t, result.Files[0]) {
		commands[hook["command"]] = true
	}
	for _, want := range []string{"gentle-ai review stop-hook --agent claude-code", "gentle-ai telemetry runtime claude --json", "gentle-ai trust stop-hook --agent claude-code"} {
		if !commands[want] {
			t.Fatalf("Stop hooks %v, want %q", commands, want)
		}
	}
}

func TestInstallTrustStopHookWritesCursorStopHook(t *testing.T) {
	home := t.TempDir()
	adapter, err := agents.NewAdapter(model.AgentCursor)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".cursor", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := []byte("{\n  \"version\": 1,\n  \"hooks\": {\n    \"sessionStart\": [{ \"command\": \"echo keep\" }],\n    \"stop\": [{ \"command\": \"echo other\", \"timeout\": 10 }]\n  }\n}\n")
	if err := os.WriteFile(path, existing, 0o644); err != nil {
		t.Fatal(err)
	}

	first, err := InstallTrustStopHook(home, adapter)
	rulePath := filepath.Join(home, ".cursor", "rules", "gentle-trust.mdc")
	if err != nil || !first.Changed || len(first.Files) != 2 || first.Files[0] != path || first.Files[1] != rulePath {
		t.Fatalf("first = %+v, %v", first, err)
	}
	rule, err := os.ReadFile(rulePath)
	if err != nil || !strings.Contains(string(rule), "alwaysApply: true") || !strings.Contains(string(rule), "A text log is not evidence.") {
		t.Fatalf("rule %q, err %v", rule, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "\"loop_limit\": null") {
		t.Fatalf("hooks.json = %s, want loop_limit null", body)
	}
	var root struct {
		Version float64 `json:"version"`
		Hooks   map[string][]struct {
			Command string  `json:"command"`
			Timeout float64 `json:"timeout"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatal(err)
	}
	if root.Version != 1 || root.Hooks["sessionStart"][0].Command != "echo keep" {
		t.Fatalf("root = %+v, want version 1 and the other hook kept", root)
	}
	stop := root.Hooks["stop"]
	if len(stop) != 2 || stop[0].Command != "echo other" || stop[1].Command != "gentle-ai trust stop-hook --agent cursor" || stop[1].Timeout != 180 {
		t.Fatalf("stop = %+v", stop)
	}
	start := root.Hooks["sessionStart"]
	if len(start) != 2 || start[0].Command != "echo keep" || start[1].Command != "gentle-ai trust session-hook --agent cursor" {
		t.Fatalf("sessionStart = %+v", start)
	}

	before := string(body)
	second, err := InstallTrustStopHook(home, adapter)
	after, readErr := os.ReadFile(path)
	if err != nil || readErr != nil || second.Changed || string(after) != before {
		t.Fatalf("second = %+v, %v; want unchanged", second, err)
	}
}

func TestInstallTrustStopHookSkipsAgentsWithoutStopHooks(t *testing.T) {
	adapter, err := agents.NewAdapter(model.AgentOpenCode)
	if err != nil {
		t.Fatal(err)
	}
	result, err := InstallTrustStopHook(t.TempDir(), adapter)
	if err != nil || result.Changed || len(result.Files) != 0 {
		t.Fatalf("result = %+v, %v", result, err)
	}
}
