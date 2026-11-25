package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const trustHelp = `gentle-ai trust — Opt-in agent trust layer for a project

USAGE
  gentle-ai trust init --cwd <project-root>
  gentle-ai trust status --cwd <project-root>

COMMANDS
  init    Create .gentle-ai/trust.yaml with the default enabled configuration
  status  Report whether the trust layer is enabled for the project

OPTIONS
  --cwd <project-root>  Git work tree root of the project (required)
  --help, -h            Show this help

The trust layer is off unless .gentle-ai/trust.yaml exists and enables it.
init never replaces an existing configuration.
`

const trustUsage = "usage: gentle-ai trust <init|status> --cwd <project-root>"

// RunTrust dispatches the trust command family.
func RunTrust(args []string, stdout io.Writer) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		_, _ = io.WriteString(stdout, trustHelp)
		return nil
	}
	if len(args) != 3 || args[1] != "--cwd" || strings.TrimSpace(args[2]) == "" {
		return errors.New(trustUsage)
	}
	switch args[0] {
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
