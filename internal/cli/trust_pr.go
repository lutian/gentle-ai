package cli

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
)

const trustPRUsage = "usage: gentle-ai trust pr --cwd <project-root> --feature <name> --spec <spec-file> --risk <summary> [--base <branch>] [--title <title>] [--base-ref <ref>]"

// trustPRCommand runs gh; tests replace it.
var trustPRCommand = func(dir string, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

// runTrustPR opens a pull request whose body is a complete evidence package.
// It never pushes and never merges: both stay with the developer.
func runTrustPR(args []string, stdout io.Writer) error {
	base, title := "main", ""
	var rest []string
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--base" && i+1 < len(args):
			base = args[i+1]
			i++
		case args[i] == "--title" && i+1 < len(args):
			title = args[i+1]
			i++
		default:
			rest = append(rest, args[i])
		}
	}
	opts, ok := parseTrustEvidenceOptions(rest)
	if !ok || !trustCIRefPattern.MatchString(base) || strings.Contains(base, "..") {
		return errors.New(trustPRUsage)
	}
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return err
	}
	branchOut, err := gitOutput(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch := strings.TrimSpace(branchOut)
	if err != nil || branch == "" {
		return fmt.Errorf("trust pr: HEAD in %s is not on a branch; check out the feature branch and rerun 'gentle-ai trust pr --cwd %s ...'", root, root)
	}
	if branch == base {
		return fmt.Errorf("trust pr: %s is the base branch; check out the feature branch, or pass --base with the branch to merge into, and rerun 'gentle-ai trust pr --cwd %s ...'", branch, root)
	}
	upstream, err := gitOutput(root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}")
	if err != nil || strings.TrimSpace(upstream) == "" {
		return fmt.Errorf("trust pr: %s is not pushed; push it with 'git push -u origin %s' and rerun 'gentle-ai trust pr --cwd %s ...'", branch, branch, root)
	}
	ahead, err := gitOutput(root, "rev-list", "--count", "@{u}..HEAD")
	if err != nil {
		return fmt.Errorf("trust pr: compare %s with %s: %w; rerun 'gentle-ai trust pr --cwd %s ...'", branch, strings.TrimSpace(upstream), err, root)
	}
	if strings.TrimSpace(ahead) != "0" {
		return fmt.Errorf("trust pr: %s has commits that are not pushed to %s; push them with 'git push' and rerun 'gentle-ai trust pr --cwd %s ...'", branch, strings.TrimSpace(upstream), root)
	}
	evidence, err := buildTrustEvidence(opts, stdout)
	if err != nil {
		return err
	}
	if title == "" {
		subject, err := gitOutput(root, "log", "-1", "--format=%s")
		if err != nil {
			return fmt.Errorf("trust pr: read the last commit subject: %w; pass --title and rerun 'gentle-ai trust pr --cwd %s ...'", err, root)
		}
		title = strings.TrimSpace(subject)
	}
	body := filepath.Join(evidence.Dir, "EVIDENCE.md")
	out, err := trustPRCommand(root, "gh", "pr", "create", "--base", base, "--head", branch, "--title", title, "--body-file", body)
	if err != nil {
		return fmt.Errorf("trust pr: gh pr create failed: %v: %s; check 'gh auth login' and rerun 'gentle-ai trust pr --cwd %s ...'", err, strings.TrimSpace(string(out)), root)
	}
	_, _ = fmt.Fprintf(stdout, "%s\ntrust pr: opened with the evidence in %s; merging stays with you\n", strings.TrimSpace(string(out)), body)
	return nil
}
