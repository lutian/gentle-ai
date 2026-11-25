package trust

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func TestMergeHookBlockRunsBeforeExistingShellHookOnce(t *testing.T) {
	existing := "#!/usr/bin/env bash\ngga run || exit 1\nexit 0\n"

	once, err := MergeHookBlock(existing, HookPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := MergeHookBlock(once, HookPreCommit)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(once, "#!/usr/bin/env bash\n"+hookBlockStart+"\n") || !strings.HasSuffix(once, "gga run || exit 1\nexit 0\n") {
		t.Fatalf("hook = %q, want the block right after the shebang so a trailing exit cannot skip it", once)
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

	if !strings.Contains(got, `gentle-ai trust pre-push --cwd "$root" --remote "$1" < "$trust_refs"`) {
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

func TestPrePushBlockGivesStdinBackToTheRestOfTheHook(t *testing.T) {
	got := mustMerge(t, "#!/bin/sh\nwhile read local_ref rest; do echo \"$local_ref\"; done\n", HookPrePush)

	for _, want := range []string{
		`trust_refs="$(mktemp)" || exit 1`,
		`cat > "$trust_refs"`,
		`gentle-ai trust pre-push --cwd "$root" --remote "$1" < "$trust_refs" || { rm -f "$trust_refs"; exit 1; }`,
		`exec < "$trust_refs"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("hook = %q, want %q", got, want)
		}
	}
}

func TestMergeHookBlockMovesAnAppendedBlockBeforeTheForeignExit(t *testing.T) {
	legacy := "#!/bin/sh\nexit 0\n" + hookBlock(HookPreCommit)

	got := mustMerge(t, legacy, HookPreCommit)

	if !strings.HasPrefix(got, "#!/bin/sh\n"+hookBlockStart+"\n") || !strings.HasSuffix(got, "\nexit 0\n") || strings.Count(got, hookBlockStart) != 1 {
		t.Fatalf("hook = %q, want the old appended block moved right after the shebang", got)
	}
}

func TestPrePushHookHandsRefsToTheForeignHookAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	bin := filepath.Join(dir, "bin")
	scratch := filepath.Join(dir, "tmp")
	for _, d := range []string{bin, scratch} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fake := "#!/bin/sh\ncat > \"" + filepath.Join(dir, "trust-saw") + "\"\n"
	if err := os.WriteFile(filepath.Join(bin, "gentle-ai"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(dir, "pre-push")
	foreign := "#!/bin/sh\nwhile read local_ref rest; do echo \"foreign saw $local_ref\"; done\n"
	if err := os.WriteFile(hook, []byte(mustMerge(t, foreign, HookPrePush)), 0o755); err != nil {
		t.Fatal(err)
	}
	refs := "refs/heads/main 1111 refs/heads/main 2222\n"

	cmd := exec.Command("sh", hook, "origin", "../remote.git")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(refs)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+scratch)
	out, err := cmd.CombinedOutput()

	if err != nil {
		t.Fatalf("hook: %v: %s", err, out)
	}
	if string(out) != "foreign saw refs/heads/main\n" {
		t.Fatalf("hook output = %q, want the foreign hook to read the refs", out)
	}
	if saw, _ := os.ReadFile(filepath.Join(dir, "trust-saw")); string(saw) != refs {
		t.Fatalf("trust pre-push read %q, want %q", saw, refs)
	}
	if left, _ := os.ReadDir(scratch); len(left) != 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}
