package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const trustHelp = `gentle-ai trust — Opt-in agent trust layer for a project

USAGE
  gentle-ai trust init --cwd <project-root>
  gentle-ai trust status --cwd <project-root>
  gentle-ai trust check --cwd <project-root> [--base-ref <ref>] [--json]
  gentle-ai trust baseline --cwd <project-root> --tighten
  gentle-ai trust hooks <install|uninstall> --cwd <project-root>
  gentle-ai trust pre-push --cwd <project-root> [--remote <name>]
  gentle-ai trust env <up|down> --cwd <project-root> --feature <name>
  gentle-ai trust run --cwd <project-root> --feature <name> [--json]
  gentle-ai trust kit list [--cwd <project-root>] [--json]
  gentle-ai trust kit show <stack>
  gentle-ai trust kit save <stack> --cwd <project-root> --driver <name>
                           --detect <file>... --file <glob>...
                           [--requires <program>]... [--setup <command>]... [--force]
  gentle-ai trust kit apply <stack> --cwd <project-root>
  gentle-ai trust evidence --cwd <project-root> --feature <name> --spec <spec-file>
                          [--risk <summary>] [--base-ref <ref>]
  gentle-ai trust pr --cwd <project-root> --feature <name> --spec <spec-file>
                    --risk <summary> [--base <branch>] [--title <title>]
                    [--base-ref <ref>]
  gentle-ai trust ci init --cwd <project-root> [--gentle-ai-repo <https-url>]
                         [--gentle-ai-ref <branch-or-tag>] [--force]
  gentle-ai trust stop-hook --agent <claude-code|codex|cursor>
  gentle-ai trust session-hook --agent cursor

COMMANDS
  init      Create .gentle-ai/trust.yaml and record existing violations in
            .gentle-ai/guardrails-baseline.txt
  status    Report whether the trust layer is enabled for the project
  check     Run the guardrails over tracked and unignored files; exits non-zero
            on violations beyond the baseline, baseline growth, weakened
            guardrails, a stale feature map, or an existing E2E test edited or
            deleted without a new entry in .gentle-ai/test-changes.yaml,
            relative to the base revision, or a recorded stub response its
            OpenAPI contract does not allow
  baseline  With --tighten, lower the baseline to the violations that remain
  hooks     Install or remove the trust block in the git pre-commit and
            pre-push hooks (honors core.hooksPath; runs before existing shell
            hooks; refuses non-shell, non-executable, or symlinked hooks)
  pre-push  Read git pre-push refs on stdin and check the committed files of
            the checked-out branch against the newest commit the remote
            already has; refuses while tracked files have uncommitted changes
  env       Start or remove the feature's isolated Docker Compose project
            (environment.compose plus environment.dependencies: pinned real
            services such as databases, or HTTP stubs from an OpenAPI
            contract or recordings; each port variable gets a free host
            port; state lives under the git directory)
  run       Run every configured driver against the feature environment and
            store logs and report.json under the git directory
  kit       Reuse a test base across projects: save copies a working driver
            and its test files into the per-developer kit store
            ($GENTLE_AI_TRUST_KITS, else $XDG_DATA_HOME or ~/.local/share
            under gentle-ai/trust/kits); list shows the kits and which fit
            the project; apply copies a kit's files without replacing any
            the project has and prints the driver entry to add
  ci        Write .github/workflows/gentle-trust.yml: on every pull request it
            builds gentle-ai from --gentle-ai-repo at --gentle-ai-ref (default
            upstream main), sets up what the drivers need, checks the
            guardrails against the base, runs the drivers in the feature
            environment ci, and uploads the evidence as an artifact
  evidence  Build the PR evidence package from the latest run of --feature:
            a checklist of every S# in --spec (proven by a passing driver the
            feature map links to it, or justified in
            .gentle-ai/unproven-specs.yaml), the driver results, videos and
            screenshots of drivers with screens, a clean trust check, and the
            --risk summary. Lists every missing part and writes nothing until
            all are there; then writes EVIDENCE.md under the git directory
  pr        Open a pull request whose body is the evidence package: refuses
            unless the branch is pushed with no unpushed commits and the
            evidence is complete, then runs 'gh pr create' against --base
            (default main) with --title (default the last commit subject).
            It never pushes and never merges
  eval      Prove a skill with agents: a coordinator writes the exam for
            --task, up to 3 candidates (--candidates) do the task with the
            skill in their own git worktrees, a tool-free judge scores every
            criterion, and the coordinator revises the skill, for up to 3
            iterations (--iterations). Passes only when every candidate meets
            every criterion; a passing revision is written back to SKILL.md.
            Runs claude headless by default (--model, --agent claude-code).
            Inside Cursor, or with --agent cursor, the same exam runs
            cursor-agent. A usage limit pauses the eval
            (rerun to resume), and a skill that still fails needs your
            decision. A new skill is first compared with the project's other
            skills: one doing the same or a similar job is merged into the
            existing skill, the merge is proven, and the new folder is
            removed; a taken name gets a free one. Candidates run Bash as
            your user: evaluate only skills you trust
  stop-hook Claude Code, Codex, and Cursor stop hook (installed with the
            trust-loop skill): reads the hook payload on stdin and, while
            trust check fails in the payload's project, keeps the agent in
            the loop with the lines to fix. Claude Code and Codex print
            {"decision":"block","reason":...}. Cursor prints
            {"followup_message":...} only after a completed run. After the
            check passes, Cursor still follows up while a playwright or
            android driver has no video or screenshot for this tree. Silent
            when trust is off, the check passes and those drivers are
            recorded, every line needs your decision or waits for the usage
            limit, or the same failure came back 3 times in a session
  session-hook
            Cursor sessionStart hook (installed with the trust-loop skill).
            When the project has trust enabled, prints additional_context
            that puts the agent in the same development loop Claude Code
            follows. Silent otherwise. Claude Code and Codex are unchanged

OPTIONS
  --cwd <project-root>  Git work tree root of the project (required)
  --base-ref <ref>      Revision check compares the baseline and configuration
                        against (default HEAD; CI passes the pull request base)
  --json                Print the check report as gentle-ai.trust-check/v1 JSON
                        (run: gentle-ai.trust-run/v1)
  --feature <name>      Feature environment name (lowercase letters, digits, dashes)
  --tighten             Required by baseline: the baseline may only shrink
  --remote <name>       Remote whose tracking refs base a new branch (default origin)
  --help, -h            Show this help

The trust layer is off unless .gentle-ai/trust.yaml exists and enables it.
init never replaces an existing configuration. check skips a disabled project
unless the base revision had it enabled. Guardrails: no-code-comments,
feature-isolation, react-no-use-effect, compose-no-side-effects,
fastapi-router-no-db; override them under guardrails: in .gentle-ai/trust.yaml
(disable, feature_roots, custom). Files over 1 MiB or containing NUL bytes
are not checked. Relative to the base revision, check reports
baseline-growth when the baseline adds or raises an entry and
guardrails-weakened when the configuration disables the layer or a rule,
removes a feature root, or removes or changes a custom rule.
`

const trustUsage = "usage: gentle-ai trust <init|status> --cwd <project-root> | gentle-ai trust check --cwd <project-root> [--base-ref <ref>] [--json] | gentle-ai trust baseline --cwd <project-root> --tighten | gentle-ai trust hooks <install|uninstall> --cwd <project-root> | gentle-ai trust pre-push --cwd <project-root> [--remote <name>] | gentle-ai trust env <up|down> --cwd <project-root> --feature <name> | gentle-ai trust run --cwd <project-root> --feature <name> [--json] | gentle-ai trust kit <list|show|save|apply> ... | gentle-ai trust ci init --cwd <project-root> ... | gentle-ai trust evidence --cwd <project-root> --feature <name> --spec <spec-file> ... | gentle-ai trust pr --cwd <project-root> ... | gentle-ai trust eval --cwd <project-root> --skill <skill-folder> --task <task-file> ... | gentle-ai trust stop-hook --agent <claude-code|codex|cursor> | gentle-ai trust session-hook --agent cursor"

type trustOptions struct {
	json    bool
	baseRef string
	tighten bool
	remote  string
	feature string
	// trackedOnly limits check to committed files (pre-push: untracked
	// files are not part of the push).
	trackedOnly bool
}

func parseTrustOptions(command string, rest []string) (trustOptions, bool) {
	var opts trustOptions
	for i := 0; i < len(rest); i++ {
		switch {
		case (command == "check" || command == "run") && rest[i] == "--json" && !opts.json:
			opts.json = true
		case command == "check" && rest[i] == "--base-ref" && opts.baseRef == "" && i+1 < len(rest) && strings.TrimSpace(rest[i+1]) != "":
			opts.baseRef = rest[i+1]
			i++
		case command == "baseline" && rest[i] == "--tighten" && !opts.tighten:
			opts.tighten = true
		case command == "run" && rest[i] == "--feature" && opts.feature == "" && i+1 < len(rest) && trust.ValidFeatureName(rest[i+1]):
			opts.feature = rest[i+1]
			i++
		case command == "pre-push" && rest[i] == "--remote" && opts.remote == "" && i+1 < len(rest) && strings.TrimSpace(rest[i+1]) != "":
			opts.remote = rest[i+1]
			i++
		default:
			return opts, false
		}
	}
	return opts, true
}

// RunTrust dispatches the trust command family.
func RunTrust(args []string, stdout io.Writer) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")) {
		_, _ = io.WriteString(stdout, trustHelp)
		return nil
	}
	if args[0] == "hooks" {
		return runTrustHooks(args, stdout)
	}
	if args[0] == "env" {
		return runTrustEnv(args, stdout)
	}
	if args[0] == "kit" {
		return runTrustKit(args, stdout)
	}
	if args[0] == "ci" {
		return runTrustCI(args, stdout)
	}
	if args[0] == "evidence" {
		return runTrustEvidence(args, stdout)
	}
	if args[0] == "pr" {
		return runTrustPR(args, stdout)
	}
	if args[0] == "eval" {
		return runTrustEval(args, stdout)
	}
	if args[0] == "stop-hook" {
		return runTrustStopHook(args, os.Stdin, stdout)
	}
	if args[0] == "session-hook" {
		return runTrustSessionHook(args, os.Stdin, stdout)
	}
	if len(args) < 3 || args[1] != "--cwd" || strings.TrimSpace(args[2]) == "" {
		return errors.New(trustUsage)
	}
	opts, ok := parseTrustOptions(args[0], args[3:])
	if !ok {
		return errors.New(trustUsage)
	}
	switch args[0] {
	case "check", "init", "status", "baseline", "pre-push":
	case "run":
		if opts.feature == "" {
			return errors.New(trustUsage)
		}
	default:
		return errors.New(trustUsage)
	}
	root, err := trustProjectRoot(args[2])
	if err != nil {
		return err
	}
	switch args[0] {
	case "check":
		return runTrustCheck(root, opts, stdout)
	case "baseline":
		return runTrustBaseline(root, opts, stdout)
	case "run":
		return runTrustRun(root, opts.feature, opts.json, stdout)
	case "pre-push":
		if opts.remote == "" {
			opts.remote = "origin"
		}
		return runTrustPrePush(root, opts.remote, stdout)
	case "init":
		return runTrustInit(root, stdout)
	default:
		return runTrustStatus(root, stdout)
	}
}

func runTrustStatus(root string, stdout io.Writer) error {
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
}

func runTrustInit(root string, stdout io.Writer) error {
	files, err := trustProjectFiles(root, false)
	if err != nil {
		return err
	}
	existing, err := trust.Check(root, trust.Guardrails{}, files)
	if err != nil {
		return err
	}
	path, err := trust.Init(root)
	if err != nil {
		return err
	}
	if err := writeTrustBaseline(root, trust.BaselineFrom(existing)); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("trust init: %w; %s was removed, rerun 'gentle-ai trust init --cwd %s'", err, trust.ConfigRelPath, root)
	}
	_, _ = fmt.Fprintf(stdout, "trust: initialized %s\n", path)
	_, _ = fmt.Fprintf(stdout, "trust: baseline recorded %d existing violations in %s\n", len(existing), trust.BaselineRelPath)
	return nil
}

func runTrustBaseline(root string, opts trustOptions, stdout io.Writer) error {
	if !opts.tighten {
		return fmt.Errorf("trust baseline: the baseline may only shrink; rerun 'gentle-ai trust baseline --cwd %s --tighten'", root)
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled {
		return fmt.Errorf("trust baseline: trust layer disabled; run 'gentle-ai trust init --cwd %s' first", root)
	}
	old, err := readTrustBaseline(root)
	if err != nil {
		return err
	}
	files, err := trustProjectFiles(root, false)
	if err != nil {
		return err
	}
	violations, err := trust.Check(root, cfg.Guardrails, files)
	if err != nil {
		return err
	}
	tightened := trust.Tighten(old, violations)
	if err := writeTrustBaseline(root, tightened); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "trust baseline: tightened from %d to %d tolerated violations\n", baselineTotal(old), baselineTotal(tightened))
	return nil
}

type trustCheckReport struct {
	Schema     string            `json:"schema"`
	Violations []trust.Violation `json:"violations"`
}

func runTrustCheck(root string, opts trustOptions, stdout io.Writer) error {
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	base, err := loadTrustBase(root, opts.baseRef)
	if err != nil {
		return err
	}
	var meta []trust.Violation
	if base.configFound && base.config.Enabled {
		if !found {
			meta = append(meta, trust.Violation{Path: trust.ConfigRelPath, Rule: trust.RuleGuardrailsWeakened, Message: "trust layer configuration removed"})
		} else {
			meta = append(meta, trust.ConfigWeakening(base.config, cfg)...)
		}
	}
	if !found || !cfg.Enabled {
		if len(meta) == 0 {
			if opts.json {
				return writeTrustCheckJSON(stdout, nil)
			}
			_, _ = io.WriteString(stdout, "trust check: skipped (trust layer disabled)\n")
			return nil
		}
		return reportTrustCheck(root, opts, stdout, meta, trust.BaselineResult{})
	}
	current, err := readTrustBaseline(root)
	if err != nil {
		return err
	}
	if base.configFound && base.config.Enabled {
		meta = append(meta, trust.BaselineGrowth(base.baseline, current)...)
	}
	files, err := trustProjectFiles(root, opts.trackedOnly)
	if err != nil {
		return err
	}
	violations, err := trust.Check(root, cfg.Guardrails, files)
	if err != nil {
		return err
	}
	if base.configFound && base.config.Enabled {
		e2eViolations, err := checkE2EChanges(root, base, opts.trackedOnly)
		if err != nil {
			return err
		}
		meta = append(meta, e2eViolations...)
	}
	skillViolations, err := checkSkillEvals(root, cfg, base, files, opts.trackedOnly)
	if err != nil {
		return err
	}
	meta = append(meta, skillViolations...)
	mapViolations, err := trust.CheckFeatureMap(root, cfg, files)
	if err != nil {
		return err
	}
	meta = append(meta, mapViolations...)
	stubViolations, err := trust.CheckStubContracts(root, cfg)
	if err != nil {
		return fmt.Errorf("trust check: %w; fix the recordings folder and rerun 'gentle-ai trust check --cwd %s'", err, root)
	}
	meta = append(meta, stubViolations...)
	result := trust.ApplyBaseline(violations, current)
	return reportTrustCheck(root, opts, stdout, append(meta, result.Blocking...), result)
}

func reportTrustCheck(root string, opts trustOptions, stdout io.Writer, blocking []trust.Violation, result trust.BaselineResult) error {
	if opts.json {
		if err := writeTrustCheckJSON(stdout, blocking); err != nil {
			return err
		}
	} else if len(blocking) == 0 {
		summary := "trust check: 0 guardrail violations"
		if result.Baselined > 0 || result.Tightenable > 0 {
			summary += fmt.Sprintf(" (%d baselined)", result.Baselined)
		}
		if result.Tightenable > 0 {
			summary += fmt.Sprintf("; the baseline can shrink by %d: run 'gentle-ai trust baseline --cwd %s --tighten'", result.Tightenable, root)
		}
		_, _ = io.WriteString(stdout, summary+"\n")
	} else {
		for _, v := range blocking {
			if v.Line == 0 {
				_, _ = fmt.Fprintf(stdout, "%s %s: %s\n", v.Path, v.Rule, v.Message)
				continue
			}
			_, _ = fmt.Fprintf(stdout, "%s:%d %s: %s\n", v.Path, v.Line, v.Rule, v.Message)
		}
	}
	if len(blocking) > 0 {
		return fmt.Errorf("trust check: %d guardrail violations; fix them and rerun 'gentle-ai trust check --cwd %s'", len(blocking), root)
	}
	return nil
}

type trustBase struct {
	ref         string
	configFound bool
	config      trust.Config
	baseline    trust.Baseline
}

// loadTrustBase reads the configuration and baseline at the base revision. A
// repository without commits has no base, so the first enablement passes.
func loadTrustBase(root, ref string) (trustBase, error) {
	explicit := ref != ""
	if !explicit {
		ref = "HEAD"
	}
	if err := exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", ref+"^{commit}").Run(); err != nil {
		if explicit {
			return trustBase{}, fmt.Errorf("trust check: base ref %q is not a commit; rerun 'gentle-ai trust check --cwd %s --base-ref <commit>'", ref, root)
		}
		return trustBase{baseline: trust.Baseline{}}, nil
	}
	base := trustBase{ref: ref, baseline: trust.Baseline{}}
	content, found, err := gitShowAt(root, ref, trust.ConfigRelPath)
	if err != nil || !found {
		return base, err
	}
	cfg, err := trust.ParseConfig(content)
	if err != nil {
		return trustBase{}, fmt.Errorf("trust check: %s at %s: %w; rerun 'gentle-ai trust check --cwd %s --base-ref <commit>' with a readable base", trust.ConfigRelPath, ref, err, root)
	}
	base.configFound, base.config = true, cfg
	content, found, err = gitShowAt(root, ref, trust.BaselineRelPath)
	if err != nil || !found {
		return base, err
	}
	base.baseline, err = trust.ParseBaseline(content)
	if err != nil {
		return trustBase{}, fmt.Errorf("trust check: baseline at %s: %w; rerun 'gentle-ai trust check --cwd %s --base-ref <commit>' with a readable base", ref, err, root)
	}
	return base, nil
}

// checkSkillEvals blocks every SKILL.md that differs from the base revision
// (or is new) without a passing eval of its current content. Committed-only
// checks read both the skill and its record from HEAD.
func checkSkillEvals(root string, cfg trust.Config, base trustBase, files []string, trackedOnly bool) ([]trust.Violation, error) {
	if base.ref == "" {
		return nil, nil
	}
	read := func(rel string) ([]byte, bool, error) {
		if trackedOnly {
			return gitShowAt(root, "HEAD", rel)
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("trust check: read %s: %w; rerun 'gentle-ai trust check --cwd %s'", rel, err, root)
		}
		return content, true, nil
	}
	var violations []trust.Violation
	for _, file := range files {
		if !trust.IsSkillFile(file) {
			continue
		}
		current, found, err := read(file)
		if err != nil || !found {
			if err != nil {
				return nil, err
			}
			continue
		}
		previous, existed, err := gitShowAt(root, base.ref, file)
		if err != nil {
			return nil, err
		}
		if existed && bytes.Equal(previous, current) {
			continue
		}
		if shippedSkill(path.Base(path.Dir(file)), current) {
			continue
		}
		dir := path.Dir(file)
		var record *trust.EvalRecord
		if content, found, err := read(trust.SkillEvalRecordRelPath(dir)); err != nil {
			return nil, err
		} else if found {
			parsed, err := trust.ParseEvalRecord(content)
			if err != nil {
				return nil, fmt.Errorf("trust check: %s is unreadable (%v); rerun 'gentle-ai trust eval --cwd %s --skill %s --task <task-file>' to rewrite it", trust.SkillEvalRecordRelPath(dir), err, root, dir)
			}
			record = &parsed
		}
		if v, blocked := trust.CheckSkillEval(root, cfg, dir, current, record); blocked {
			violations = append(violations, v)
		}
	}
	return violations, nil
}

// checkE2EChanges compares the E2E tests the base revision declares with the
// working tree (or HEAD for committed-only checks, which also read the
// justifications from HEAD) and asks for a fresh justification for each one
// edited or deleted.
func checkE2EChanges(root string, base trustBase, trackedOnly bool) ([]trust.Violation, error) {
	patterns := base.config.E2EPatterns()
	if len(patterns) == 0 {
		return nil, nil
	}
	listed, err := exec.Command("git", "-C", root, "ls-tree", "-r", "-z", "--name-only", base.ref).Output()
	if err != nil {
		return nil, fmt.Errorf("trust check: list the files at %s: %w; rerun 'gentle-ai trust check --cwd %s --base-ref <commit>'", base.ref, err, root)
	}
	tests := map[string]bool{}
	for _, file := range strings.Split(string(listed), "\x00") {
		if file != "" && trust.MatchesAnyGlob(file, patterns) {
			tests[file] = true
		}
	}
	if len(tests) == 0 {
		return nil, nil
	}
	// Filter in Go rather than passing the tests as pathspecs, so names with
	// glob characters stay literal and many tests never overflow argv.
	args := []string{"-C", root, "diff", "--no-renames", "--name-status", "-z", base.ref}
	if trackedOnly {
		args = append(args, "HEAD")
	}
	diff, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("trust check: compare the E2E tests with %s: %w; rerun 'gentle-ai trust check --cwd %s'", base.ref, err, root)
	}
	fields := strings.Split(strings.TrimSuffix(string(diff), "\x00"), "\x00")
	var changed []trust.FileChange
	for i := 0; i+1 < len(fields); i += 2 {
		if tests[fields[i+1]] {
			changed = append(changed, trust.FileChange{Path: fields[i+1], Deleted: strings.HasPrefix(fields[i], "D")})
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	baseContent, _, err := gitShowAt(root, base.ref, trust.TestChangesRelPath)
	if err != nil {
		return nil, err
	}
	baseChanges, err := trust.ParseTestChanges(baseContent)
	if err != nil {
		return nil, fmt.Errorf("trust check: %s at %s is unreadable (%v), so old justifications cannot be told from new ones; rerun 'gentle-ai trust check --cwd %s --base-ref <commit>' with a base where it is readable", trust.TestChangesRelPath, base.ref, err, root)
	}
	var currentContent []byte
	if trackedOnly {
		currentContent, _, err = gitShowAt(root, "HEAD", trust.TestChangesRelPath)
		if err != nil {
			return nil, err
		}
	} else {
		currentContent, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.TestChangesRelPath)))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("trust check: read %s: %w", trust.TestChangesRelPath, err)
		}
	}
	currentChanges, err := trust.ParseTestChanges(currentContent)
	if err != nil {
		return nil, fmt.Errorf("trust check: %w; fix it and rerun 'gentle-ai trust check --cwd %s'", err, root)
	}
	return trust.CheckE2EChanges(root, changed, baseChanges, currentChanges), nil
}

func gitShowAt(root, ref, rel string) ([]byte, bool, error) {
	if err := exec.Command("git", "-C", root, "cat-file", "-e", ref+":"+rel).Run(); err != nil {
		return nil, false, nil
	}
	content, err := exec.Command("git", "-C", root, "show", ref+":"+rel).Output()
	if err != nil {
		return nil, false, fmt.Errorf("trust check: read %s at %s: %w; rerun 'gentle-ai trust check --cwd %s'", rel, ref, err, root)
	}
	return content, true, nil
}

func readTrustBaseline(root string) (trust.Baseline, error) {
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.BaselineRelPath)))
	if errors.Is(err, os.ErrNotExist) {
		return trust.Baseline{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("trust: read %s: %w; rerun 'gentle-ai trust check --cwd %s'", trust.BaselineRelPath, err, root)
	}
	return trust.ParseBaseline(content)
}

// writeTrustBaseline renames a temporary sibling into place, so a symlink at
// the baseline path is replaced rather than followed.
func writeTrustBaseline(root string, b trust.Baseline) error {
	path := filepath.Join(root, filepath.FromSlash(trust.BaselineRelPath))
	fail := func(err error) error {
		return fmt.Errorf("trust: write %s: %w; rerun 'gentle-ai trust baseline --cwd %s --tighten'", trust.BaselineRelPath, err, root)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".guardrails-baseline-*.txt")
	if err != nil {
		return fail(err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b.Format()); err != nil {
		_ = tmp.Close()
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fail(err)
	}
	return nil
}

func baselineTotal(b trust.Baseline) int {
	total := 0
	for _, count := range b {
		total += count
	}
	return total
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

func trustProjectFiles(root string, trackedOnly bool) ([]string, error) {
	args := []string{"-C", root, "ls-files", "-z", "--cached"}
	if !trackedOnly {
		args = append(args, "--others", "--exclude-standard")
	}
	output, err := exec.Command("git", args...).Output()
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

// shippedSkill reports whether content is, byte for byte, a skill gentle-ai
// embeds and installs: it comes with the binary, so it needs no eval in the
// project. An edited copy is the project's own skill again.
func shippedSkill(name string, content []byte) bool {
	shipped, err := assets.FS.ReadFile("skills/" + name + "/" + trust.SkillFileName)
	return err == nil && bytes.Equal(shipped, content)
}
