package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const trustHooksUsage = "usage: gentle-ai trust hooks <install|uninstall> --cwd <project-root>"

var trustStdin io.Reader = os.Stdin

type plannedHook struct {
	name    trust.HookName
	path    string
	content string
	mode    os.FileMode
	status  string
}

func runTrustHooks(args []string, stdout io.Writer) error {
	if len(args) != 4 || (args[1] != "install" && args[1] != "uninstall") || args[2] != "--cwd" || strings.TrimSpace(args[3]) == "" {
		return errors.New(trustHooksUsage)
	}
	root, err := trustProjectRoot(args[3])
	if err != nil {
		return err
	}
	dir, err := gitHooksDir(root)
	if err != nil {
		return err
	}
	if args[1] == "install" {
		return installTrustHooks(root, dir, stdout)
	}
	return uninstallTrustHooks(root, dir, stdout)
}

func gitHooksDir(root string) (string, error) {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--git-path", "hooks").Output()
	if err != nil {
		return "", fmt.Errorf("trust hooks: resolve git hooks directory: %w; rerun 'gentle-ai trust hooks install --cwd %s'", err, root)
	}
	dir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return dir, nil
}

func readHookFile(path string) (string, os.FileMode, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0o755, nil
	}
	if err != nil {
		return "", 0, err
	}
	content, err := os.ReadFile(path)
	return string(content), info.Mode().Perm() | 0o111, err
}

func installTrustHooks(root, dir string, stdout io.Writer) error {
	var plan []plannedHook
	for _, name := range trust.ManagedHooks {
		path := filepath.Join(dir, string(name))
		existing, mode, err := readHookFile(path)
		if err != nil {
			return fmt.Errorf("trust hooks: read %s: %w; rerun 'gentle-ai trust hooks install --cwd %s'", path, err, root)
		}
		merged, err := trust.MergeHookBlock(existing, name)
		if errors.Is(err, trust.ErrHookNotShell) {
			return fmt.Errorf("trust hooks: %s is not a shell script (%s); add 'gentle-ai trust check --cwd %s' to it yourself, or make it a shell hook and rerun 'gentle-ai trust hooks install --cwd %s'", name, path, root, root)
		}
		if err != nil {
			return err
		}
		status := fmt.Sprintf("installed %s (%s)", name, path)
		switch {
		case merged == existing:
			status = fmt.Sprintf("%s already installed", name)
		case strings.TrimSpace(existing) != "" && trust.HasHookBlock(existing):
			status = fmt.Sprintf("updated %s (%s)", name, path)
		case strings.TrimSpace(existing) != "":
			status = fmt.Sprintf("added to existing %s (%s)", name, path)
		}
		plan = append(plan, plannedHook{name: name, path: path, content: merged, mode: mode, status: status})
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("trust hooks: create %s: %w; rerun 'gentle-ai trust hooks install --cwd %s'", dir, err, root)
	}
	for _, hook := range plan {
		if err := writeHookFile(hook.path, hook.content, hook.mode); err != nil {
			return fmt.Errorf("trust hooks: write %s: %w; rerun 'gentle-ai trust hooks install --cwd %s'", hook.path, err, root)
		}
		_, _ = fmt.Fprintf(stdout, "trust hooks: %s\n", hook.status)
	}
	return nil
}

func uninstallTrustHooks(root, dir string, stdout io.Writer) error {
	for _, name := range trust.ManagedHooks {
		path := filepath.Join(dir, string(name))
		existing, mode, err := readHookFile(path)
		if err != nil {
			return fmt.Errorf("trust hooks: read %s: %w; rerun 'gentle-ai trust hooks uninstall --cwd %s'", path, err, root)
		}
		switch rest, removed := trust.RemoveHookBlock(existing); {
		case !removed:
			_, _ = fmt.Fprintf(stdout, "trust hooks: %s has no trust block\n", name)
		case trust.HookOnlyManaged(existing):
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("trust hooks: remove %s: %w; rerun 'gentle-ai trust hooks uninstall --cwd %s'", path, err, root)
			}
			_, _ = fmt.Fprintf(stdout, "trust hooks: removed %s\n", name)
		default:
			if err := writeHookFile(path, rest, mode); err != nil {
				return fmt.Errorf("trust hooks: write %s: %w; rerun 'gentle-ai trust hooks uninstall --cwd %s'", path, err, root)
			}
			_, _ = fmt.Fprintf(stdout, "trust hooks: removed from %s\n", name)
		}
	}
	return nil
}

func writeHookFile(path, content string, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".trust-hook-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// runTrustPrePush reads git's pre-push lines and checks the checked-out
// branch against the commit the remote already has.
func runTrustPrePush(root, remote string, stdout io.Writer) error {
	head, err := gitRevParse(root, "HEAD")
	if err != nil {
		return fmt.Errorf("trust pre-push: resolve HEAD: %w; rerun 'gentle-ai trust check --cwd %s'", err, root)
	}
	scanner := bufio.NewScanner(trustStdin)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 4 {
			continue
		}
		localRef, localSHA, remoteSHA := fields[0], fields[1], fields[3]
		if isZeroSHA(localSHA) {
			continue
		}
		if localSHA != head {
			_, _ = fmt.Fprintf(stdout, "trust pre-push: skipped %s (not checked out; CI checks it)\n", localRef)
			continue
		}
		if err := runTrustCheck(root, trustOptions{baseRef: prePushBase(root, remote, localSHA, remoteSHA)}, stdout); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("trust pre-push: read refs: %w; rerun 'gentle-ai trust check --cwd %s'", err, root)
	}
	return nil
}

func prePushBase(root, remote, localSHA, remoteSHA string) string {
	if !isZeroSHA(remoteSHA) && exec.Command("git", "-C", root, "cat-file", "-e", remoteSHA+"^{commit}").Run() == nil {
		return remoteSHA
	}
	if base, err := gitOutput(root, "merge-base", localSHA, "refs/remotes/"+remote+"/HEAD"); err == nil {
		return base
	}
	return ""
}

func gitRevParse(root, ref string) (string, error) {
	return gitOutput(root, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
}

func gitOutput(root string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

func isZeroSHA(sha string) bool {
	return strings.Trim(sha, "0") == ""
}
