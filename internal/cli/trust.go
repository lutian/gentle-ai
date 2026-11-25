package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const trustHelp = `gentle-ai trust — Opt-in agent trust layer for a project

USAGE
  gentle-ai trust init --cwd <project-root>
  gentle-ai trust status --cwd <project-root>
  gentle-ai trust check --cwd <project-root> [--json]

COMMANDS
  init    Create .gentle-ai/trust.yaml with the default enabled configuration
  status  Report whether the trust layer is enabled for the project
  check   Run the guardrails over tracked and unignored files; exits non-zero on violations

OPTIONS
  --cwd <project-root>  Git work tree root of the project (required)
  --json                Print the check report as gentle-ai.trust-check/v1 JSON
  --help, -h            Show this help

The trust layer is off unless .gentle-ai/trust.yaml exists and enables it.
init never replaces an existing configuration. check skips a disabled project.
Guardrails: no-code-comments, feature-isolation, react-no-use-effect,
compose-no-side-effects, fastapi-router-no-db; override them under guardrails:
in .gentle-ai/trust.yaml (disable, feature_roots, custom).
`

const trustUsage = "usage: gentle-ai trust <init|status> --cwd <project-root> | gentle-ai trust check --cwd <project-root> [--json]"

// RunTrust dispatches the trust command family.
func RunTrust(args []string, stdout io.Writer) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		_, _ = io.WriteString(stdout, trustHelp)
		return nil
	}
	jsonOutput := len(args) == 4 && args[0] == "check" && args[3] == "--json"
	if (len(args) != 3 && !jsonOutput) || args[1] != "--cwd" || strings.TrimSpace(args[2]) == "" {
		return errors.New(trustUsage)
	}
	switch args[0] {
	case "check":
		root, err := trustProjectRoot(args[2])
		if err != nil {
			return err
		}
		return runTrustCheck(root, jsonOutput, stdout)
	case "init":
		root, err := trustProjectRoot(args[2])
		if err != nil {
			return err
		}
		path, err := trust.Init(root)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "trust: initialized %s\n", path)
		return nil
	case "status":
		root, err := trustProjectRoot(args[2])
		if err != nil {
			return err
		}
		cfg, found, err := trust.Load(root)
		if err != nil {
			return err
		}
		switch {
		case !found:
			_, _ = fmt.Fprintf(stdout, "trust: disabled (no %s; run 'gentle-ai trust init --cwd <project-root>')\n", trust.ConfigRelPath)
		case !cfg.Enabled:
			_, _ = fmt.Fprintf(stdout, "trust: disabled (%s sets enabled: false)\n", trust.ConfigRelPath)
		default:
			_, _ = fmt.Fprintf(stdout, "trust: enabled (%s, version %d)\n", trust.ConfigRelPath, cfg.Version)
		}
		return nil
	default:
		return errors.New(trustUsage)
	}
}

type trustCheckReport struct {
	Schema     string            `json:"schema"`
	Violations []trust.Violation `json:"violations"`
}

func runTrustCheck(root string, jsonOutput bool, stdout io.Writer) error {
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled {
		if jsonOutput {
			return writeTrustCheckJSON(stdout, nil)
		}
		_, _ = io.WriteString(stdout, "trust check: skipped (trust layer disabled)\n")
		return nil
	}
	files, err := trustProjectFiles(root)
	if err != nil {
		return err
	}
	violations, err := trust.Check(root, cfg.Guardrails, files)
	if err != nil {
		return err
	}
	if jsonOutput {
		if err := writeTrustCheckJSON(stdout, violations); err != nil {
			return err
		}
	} else if len(violations) == 0 {
		_, _ = io.WriteString(stdout, "trust check: 0 guardrail violations\n")
	} else {
		for _, v := range violations {
			_, _ = fmt.Fprintf(stdout, "%s:%d %s: %s\n", v.Path, v.Line, v.Rule, v.Message)
		}
	}
	if len(violations) > 0 {
		return fmt.Errorf("trust check: %d guardrail violations; fix them and rerun 'gentle-ai trust check --cwd %s'", len(violations), root)
	}
	return nil
}

func writeTrustCheckJSON(stdout io.Writer, violations []trust.Violation) error {
	if violations == nil {
		violations = []trust.Violation{}
	}
	encoded, err := json.Marshal(trustCheckReport{Schema: "gentle-ai.trust-check/v1", Violations: violations})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", encoded)
	return err
}

func trustProjectFiles(root string) ([]string, error) {
	output, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("list project files: %w", err)
	}
	var files []string
	for _, rel := range strings.Split(string(output), "\x00") {
		if rel == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, rel)
	}
	return files, nil
}

func trustProjectRoot(candidate string) (string, error) {
	canonical, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve project root %q: %w", candidate, err)
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return "", fmt.Errorf("resolve project root %q: %w", candidate, err)
	}
	gitRoot, err := gitShowTopLevel(canonical)
	if err != nil {
		return "", fmt.Errorf("%q is not inside a git work tree: %w", candidate, err)
	}
	canonicalRoot, err := filepath.EvalSymlinks(gitRoot)
	if err != nil {
		return "", fmt.Errorf("resolve project root %q: %w", gitRoot, err)
	}
	if canonicalRoot != canonical {
		return "", fmt.Errorf("%q is not the git work tree root; rerun 'gentle-ai trust <init|status> --cwd %s'", candidate, canonicalRoot)
	}
	return canonical, nil
}
