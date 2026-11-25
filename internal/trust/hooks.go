package trust

import (
	"errors"
	"strings"
)

// HookName is a git hook the trust layer manages.
type HookName string

// Hooks the trust layer installs.
const (
	HookPreCommit HookName = "pre-commit"
	HookPrePush   HookName = "pre-push"
)

// ManagedHooks lists the hooks in install order.
var ManagedHooks = []HookName{HookPreCommit, HookPrePush}

// ErrHookNotShell reports an existing hook the installer cannot extend safely.
var ErrHookNotShell = errors.New("existing hook is not a shell script")

const (
	hookBlockStart = "# >>> gentle-ai trust (managed by 'gentle-ai trust hooks') >>>"
	hookBlockEnd   = "# <<< gentle-ai trust <<<"
	hookShebang    = "#!/bin/sh"
)

func hookBlock(hook HookName) string {
	command := `gentle-ai trust check --cwd "$root" || exit 1`
	if hook == HookPrePush {
		command = `gentle-ai trust pre-push --cwd "$root" --remote "$1" || exit 1`
	}
	return hookBlockStart + "\n" +
		`root="$(git rev-parse --show-toplevel)" || exit 1` + "\n" +
		"if ! command -v gentle-ai >/dev/null 2>&1; then\n" +
		`  echo "gentle-ai trust: gentle-ai is not on PATH; install it or run 'gentle-ai trust hooks uninstall --cwd $root'" >&2` + "\n" +
		"  exit 1\n" +
		"fi\n" +
		command + "\n" +
		hookBlockEnd + "\n"
}

func isShellHook(content string) bool {
	firstLine, _, _ := strings.Cut(content, "\n")
	if !strings.HasPrefix(firstLine, "#!") {
		return false
	}
	fields := strings.Fields(strings.TrimPrefix(firstLine, "#!"))
	if len(fields) == 0 {
		return false
	}
	interpreter := fields[0]
	if strings.HasSuffix(interpreter, "/env") && len(fields) > 1 {
		interpreter = fields[1]
	}
	interpreter = interpreter[strings.LastIndex(interpreter, "/")+1:]
	switch interpreter {
	case "sh", "bash", "dash", "zsh", "ksh":
		return true
	default:
		return false
	}
}

// MergeHookBlock returns the hook content with the managed block installed:
// a new hook when content is empty, the block appended to a foreign shell
// hook, or the existing block replaced in place.
func MergeHookBlock(content string, hook HookName) (string, error) {
	if strings.TrimSpace(content) == "" {
		return hookShebang + "\n" + hookBlock(hook), nil
	}
	if !isShellHook(content) {
		return "", ErrHookNotShell
	}
	if start, end, ok := findHookBlock(content); ok {
		return content[:start] + hookBlock(hook) + content[end:], nil
	}
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + hookBlock(hook), nil
}

// RemoveHookBlock strips the managed block and reports whether it was there.
func RemoveHookBlock(content string) (string, bool) {
	start, end, ok := findHookBlock(content)
	if !ok {
		return content, false
	}
	return content[:start] + content[end:], true
}

// HookOnlyManaged reports whether removing the block leaves only the shebang,
// so the installer may delete the file it created.
func HookOnlyManaged(content string) bool {
	rest, removed := RemoveHookBlock(content)
	return removed && strings.TrimSpace(rest) == hookShebang
}

// HasHookBlock reports whether the managed block is installed.
func HasHookBlock(content string) bool {
	_, _, ok := findHookBlock(content)
	return ok
}

func findHookBlock(content string) (int, int, bool) {
	start := strings.Index(content, hookBlockStart+"\n")
	if start < 0 {
		return 0, 0, false
	}
	rel := strings.Index(content[start:], hookBlockEnd+"\n")
	if rel < 0 {
		return 0, 0, false
	}
	return start, start + rel + len(hookBlockEnd) + 1, true
}
