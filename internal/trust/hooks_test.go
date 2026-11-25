package trust

import (
	"errors"
	"strings"
	"testing"
)

func TestMergeHookBlockCreatesShellHook(t *testing.T) {
	got, err := MergeHookBlock("", HookPreCommit)

	if err != nil {
		t.Fatalf("MergeHookBlock error = %v", err)
	}
	if !strings.HasPrefix(got, "#!/bin/sh\n") {
		t.Fatalf("hook = %q, want sh shebang first", got)
	}
	if !strings.Contains(got, hookBlockStart+"\n") || !strings.Contains(got, hookBlockEnd+"\n") {
		t.Fatalf("hook = %q, want managed block markers", got)
	}
	if !strings.Contains(got, `gentle-ai trust check --cwd "$root"`) {
		t.Fatalf("hook = %q, want trust check invocation", got)
	}
}

func TestMergeHookBlockAppendsToExistingShellHookOnce(t *testing.T) {
	existing := "#!/usr/bin/env bash\ngga run || exit 1\n"

	once, err := MergeHookBlock(existing, HookPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := MergeHookBlock(once, HookPreCommit)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(once, existing) {
		t.Fatalf("hook = %q, want existing content kept first", once)
	}
	if twice != once {
		t.Fatalf("second merge = %q, want idempotent %q", twice, once)
	}
	if strings.Count(twice, hookBlockStart) != 1 {
		t.Fatalf("hook = %q, want exactly one managed block", twice)
	}
}

func TestMergeHookBlockRefusesNonShellHook(t *testing.T) {
	_, err := MergeHookBlock("#!/usr/bin/env node\nrequire('x')\n", HookPrePush)

	if !errors.Is(err, ErrHookNotShell) {
		t.Fatalf("error = %v, want ErrHookNotShell", err)
	}
}

func TestRemoveHookBlockKeepsForeignContent(t *testing.T) {
	existing := "#!/bin/sh\ngga run || exit 1\n"
	merged, err := MergeHookBlock(existing, HookPrePush)
	if err != nil {
		t.Fatal(err)
	}

	got, removed := RemoveHookBlock(merged)

	if !removed || got != existing {
		t.Fatalf("RemoveHookBlock = %q, %v; want %q, true", got, removed, existing)
	}
	if _, removed := RemoveHookBlock(existing); removed {
		t.Fatal("RemoveHookBlock reported removal on a hook without the block")
	}
	if !HookOnlyManaged(mustMerge(t, "", HookPrePush)) {
		t.Fatal("HookOnlyManaged = false for a hook the installer created")
	}
	if HookOnlyManaged(merged) {
		t.Fatal("HookOnlyManaged = true for a hook with foreign content")
	}
}

func TestPrePushBlockPassesTheRemoteName(t *testing.T) {
	got := mustMerge(t, "", HookPrePush)

	if !strings.Contains(got, `gentle-ai trust pre-push --cwd "$root" --remote "$1" || exit 1`) {
		t.Fatalf("hook = %q, want trust pre-push invocation", got)
	}
}

func mustMerge(t *testing.T, existing string, hook HookName) string {
	t.Helper()
	got, err := MergeHookBlock(existing, hook)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
