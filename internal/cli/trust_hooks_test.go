package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const trustBlockStart = "# >>> gentle-ai trust (managed by 'gentle-ai trust hooks') >>>"

func readHook(t *testing.T, dir, name string) (string, os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content), info.Mode().Perm()
}

func TestRunTrustHooksInstallCreatesExecutableHooksIdempotently(t *testing.T) {
	root := newTrustGitRoot(t)
	hooks := filepath.Join(root, ".git", "hooks")

	out, err := runTrustCapture("hooks", "install", "--cwd", root)
	if err != nil {
		t.Fatalf("install error = %v", err)
	}
	want := "trust hooks: installed pre-commit (" + filepath.Join(hooks, "pre-commit") + ")\n" +
		"trust hooks: installed pre-push (" + filepath.Join(hooks, "pre-push") + ")\n"
	if out != want {
		t.Fatalf("install stdout = %q, want %q", out, want)
	}
	for _, name := range []string{"pre-commit", "pre-push"} {
		content, mode := readHook(t, hooks, name)
		if mode&0o111 == 0 || !strings.HasPrefix(content, "#!/bin/sh\n") || strings.Count(content, trustBlockStart) != 1 {
			t.Fatalf("%s = %q mode %v, want executable sh hook with one block", name, content, mode)
		}
	}
	first, _ := readHook(t, hooks, "pre-push")
	if !strings.Contains(first, `gentle-ai trust pre-push --cwd "$root" --remote "$1" < "$trust_refs"`) {
		t.Fatalf("pre-push = %q, want trust pre-push invocation with the remote name", first)
	}

	out, err = runTrustCapture("hooks", "install", "--cwd", root)
	if err != nil || !strings.Contains(out, "trust hooks: pre-commit already installed") {
		t.Fatalf("second install = %q, %v; want already installed", out, err)
	}
	second, _ := readHook(t, hooks, "pre-push")
	if second != first {
		t.Fatalf("second install changed pre-push to %q", second)
	}
}

func TestRunTrustHooksInstallKeepsForeignShellHookAndRespectsHooksPath(t *testing.T) {
	root := newTrustGitRoot(t)
	gitRun(t, root, "config", "core.hooksPath", ".husky")
	hooks := filepath.Join(root, ".husky")
	writeProjectFile(t, root, ".husky/pre-commit", "#!/usr/bin/env bash\ngga run || exit 1\n")
	if err := os.Chmod(filepath.Join(hooks, "pre-commit"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := runTrustCapture("hooks", "install", "--cwd", root); err != nil {
		t.Fatalf("install error = %v", err)
	}

	content, _ := readHook(t, hooks, "pre-commit")
	if !strings.HasPrefix(content, "#!/usr/bin/env bash\n"+trustBlockStart) || !strings.HasSuffix(content, "gga run || exit 1\n") {
		t.Fatalf("pre-commit = %q, want the block first and foreign content kept after it", content)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf(".git/hooks/pre-commit stat = %v, want untouched when core.hooksPath is set", err)
	}
}

func TestRunTrustHooksInstallRefusesNonShellHookWithoutWriting(t *testing.T) {
	root := newTrustGitRoot(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/usr/bin/env node\nrequire('x')\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := runTrustCapture("hooks", "install", "--cwd", root)

	if err == nil || !strings.Contains(err.Error(), "pre-push is not a shell script") || !strings.Contains(err.Error(), "gentle-ai trust hooks install --cwd") {
		t.Fatalf("install error = %v, want non-shell refusal naming the rerun", err)
	}
	if _, statErr := os.Stat(filepath.Join(hooks, "pre-commit")); !os.IsNotExist(statErr) {
		t.Fatalf("pre-commit stat = %v, want nothing written when any hook is refused", statErr)
	}
}

func TestRunTrustHooksUninstallRemovesOnlyTheBlock(t *testing.T) {
	root := newTrustGitRoot(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := "#!/bin/sh\ngga run || exit 1\n"
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(foreign), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runTrustCapture("hooks", "install", "--cwd", root); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("hooks", "uninstall", "--cwd", root)

	if err != nil {
		t.Fatalf("uninstall error = %v", err)
	}
	if want := "trust hooks: removed from pre-commit\ntrust hooks: removed pre-push\n"; out != want {
		t.Fatalf("uninstall stdout = %q, want %q", out, want)
	}
	if content, _ := readHook(t, hooks, "pre-commit"); content != foreign {
		t.Fatalf("pre-commit = %q, want foreign content restored", content)
	}
	if _, statErr := os.Stat(filepath.Join(hooks, "pre-push")); !os.IsNotExist(statErr) {
		t.Fatalf("pre-push stat = %v, want the installer-created hook deleted", statErr)
	}
	out, err = runTrustCapture("hooks", "uninstall", "--cwd", root)
	if err != nil || out != "trust hooks: pre-commit has no trust block\ntrust hooks: pre-push has no trust block\n" {
		t.Fatalf("second uninstall = %q, %v", out, err)
	}
}

func TestRunTrustHooksRejectsUnknownUsage(t *testing.T) {
	root := newTrustGitRoot(t)
	for _, args := range [][]string{
		{"hooks", "--cwd", root},
		{"hooks", "status", "--cwd", root},
		{"hooks", "install", "--cwd", root, "--json"},
	} {
		if _, err := runTrustCapture(args...); err == nil || !strings.Contains(err.Error(), "gentle-ai trust hooks <install|uninstall> --cwd <project-root>") {
			t.Fatalf("RunTrust(%v) error = %v, want usage", args, err)
		}
	}
}

func prePushWithStdin(t *testing.T, root, stdin string) (string, error) {
	t.Helper()
	previous := trustStdin
	trustStdin = strings.NewReader(stdin)
	t.Cleanup(func() { trustStdin = previous })
	return runTrustCapture("pre-push", "--cwd", root, "--remote", "origin")
}

const zeroSHA = "0000000000000000000000000000000000000000"

func TestRunTrustPrePushChecksAgainstTheRemoteCommit(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	remote := commitAll(t, root, "enable trust")
	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [no-code-comments]\n")
	commitAll(t, root, "weaken")
	writeProjectFile(t, root, "web/b.ts", "export const b = 1\n")
	local := commitAll(t, root, "unrelated")

	out, err := prePushWithStdin(t, root, "refs/heads/main "+local+" refs/heads/main "+remote+"\n")

	if err == nil || !strings.Contains(out, "guardrails-weakened: rule no-code-comments disabled\n") {
		t.Fatalf("pre-push = %q, %v; want weakening across pushed commits to block", out, err)
	}
}

func TestRunTrustPrePushSkipsDeletionsAndRefsNotCheckedOut(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	head := commitAll(t, root, "enable trust")
	gitRun(t, root, "branch", "other")
	writeProjectFile(t, root, "web/b.ts", "export const b = 1\n")
	other := commitAll(t, root, "move head")
	gitRun(t, root, "update-ref", "refs/heads/other", head)

	out, err := prePushWithStdin(t, root,
		"(delete) "+zeroSHA+" refs/heads/gone "+head+"\n"+
			"refs/heads/other "+head+" refs/heads/other "+zeroSHA+"\n"+
			"refs/heads/main "+other+" refs/heads/main "+head+"\n")

	if err != nil {
		t.Fatalf("pre-push error = %v (stdout %q)", err, out)
	}
	if want := "trust pre-push: skipped refs/heads/other (not checked out; CI checks it)\ntrust check: 0 guardrail violations\n"; out != want {
		t.Fatalf("pre-push stdout = %q, want %q", out, want)
	}
}

func TestRunTrustHooksInstallRefusesDisabledAndSymlinkedHooks(t *testing.T) {
	root := newTrustGitRoot(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	disabled := filepath.Join(hooks, "pre-commit")
	if err := os.WriteFile(disabled, []byte("#!/bin/sh\ngga run\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := runTrustCapture("hooks", "install", "--cwd", root)
	if err == nil || !strings.Contains(err.Error(), "pre-commit is not executable") {
		t.Fatalf("install error = %v, want refusal for a disabled hook", err)
	}
	if info, _ := os.Stat(disabled); info.Mode().Perm()&0o111 != 0 {
		t.Fatalf("pre-commit mode = %v, want it left disabled", info.Mode())
	}

	if err := os.Remove(disabled); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(root, "scripts", "pre-commit")
	writeProjectFile(t, root, "scripts/pre-commit", "#!/bin/sh\ngga run\n")
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, disabled); err != nil {
		t.Fatal(err)
	}

	_, err = runTrustCapture("hooks", "install", "--cwd", root)
	if err == nil || !strings.Contains(err.Error(), "pre-commit is a symlink") {
		t.Fatalf("install error = %v, want refusal for a symlinked hook", err)
	}
	if info, _ := os.Lstat(disabled); info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("pre-commit symlink was replaced")
	}
}

func TestRunTrustPrePushRefusesUncommittedChanges(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	remote := commitAll(t, root, "enable trust")
	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [no-code-comments]\n")
	local := commitAll(t, root, "weaken")
	enableTrust(t, root, "version: 1\nenabled: true\n")

	_, err := prePushWithStdin(t, root, "refs/heads/main "+local+" refs/heads/main "+remote+"\n")

	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") || !strings.Contains(err.Error(), "gentle-ai trust check --cwd") {
		t.Fatalf("pre-push error = %v, want refusal while the work tree differs from the pushed commit", err)
	}
}

func TestRunTrustPrePushBasesNewBranchOnTheRemoteTrackingRefs(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	pushed := commitAll(t, root, "enable trust")
	gitRun(t, root, "update-ref", "refs/remotes/origin/main", pushed)
	enableTrust(t, root, "version: 1\nenabled: true\nguardrails:\n  disable: [no-code-comments]\n")
	commitAll(t, root, "weaken")
	writeProjectFile(t, root, "web/b.ts", "export const b = 1\n")
	local := commitAll(t, root, "unrelated")

	out, err := prePushWithStdin(t, root, "refs/heads/feature "+local+" refs/heads/feature "+zeroSHA+"\n")

	if err == nil || !strings.Contains(out, "guardrails-weakened: rule no-code-comments disabled\n") {
		t.Fatalf("pre-push = %q, %v; want a new branch based on the remote's known commits", out, err)
	}
}

func TestRunTrustPrePushReportsWhenNoRemoteBaseExists(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	local := commitAll(t, root, "enable trust")

	out, err := prePushWithStdin(t, root, "refs/heads/main "+local+" refs/heads/main "+zeroSHA+"\n")

	if err != nil {
		t.Fatalf("pre-push error = %v", err)
	}
	if want := "trust pre-push: origin has none of these commits; checking against the first commit (CI checks the pull request base)\n"; !strings.HasPrefix(out, want) {
		t.Fatalf("pre-push stdout = %q, want prefix %q", out, want)
	}
}

func TestRunTrustHooksUninstallNamesASymlinkedHook(t *testing.T) {
	root := newTrustGitRoot(t)
	hooks := filepath.Join(root, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, root, "scripts/pre-commit", "#!/bin/sh\n")
	if err := os.Symlink(filepath.Join(root, "scripts", "pre-commit"), filepath.Join(hooks, "pre-commit")); err != nil {
		t.Fatal(err)
	}

	out, err := runTrustCapture("hooks", "uninstall", "--cwd", root)

	if err != nil || !strings.HasPrefix(out, "trust hooks: pre-commit is a symlink; remove the trust block from the script it points to\n") {
		t.Fatalf("uninstall = %q, %v", out, err)
	}
}

func TestRunTrustPrePushIgnoresUntrackedFiles(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	local := commitAll(t, root, "enable trust")
	writeProjectFile(t, root, "notes.txt", "scratch\n")

	if out, err := prePushWithStdin(t, root, "refs/heads/main "+local+" refs/heads/main "+local+"\n"); err != nil {
		t.Fatalf("pre-push = %q, %v; want an untracked scratch file not to block", out, err)
	}
}

func TestRunTrustPrePushDoesNotCheckUntrackedFiles(t *testing.T) {
	root := newTrustGitRoot(t)
	writeProjectFile(t, root, "web/a.ts", "export const a = 1\n")
	if _, err := runTrustCapture("init", "--cwd", root); err != nil {
		t.Fatal(err)
	}
	local := commitAll(t, root, "enable trust")
	writeProjectFile(t, root, "web/draft.ts", "// explain the draft\nexport const b = 2\n")

	if out, err := prePushWithStdin(t, root, "refs/heads/main "+local+" refs/heads/main "+local+"\n"); err != nil {
		t.Fatalf("pre-push = %q, %v; want a violation in an untracked file, which is not pushed, not to block", out, err)
	}
	if _, err := runTrustCapture("check", "--cwd", root); err == nil {
		t.Fatal("check passed; want it to still report the untracked draft before commit")
	}
}
