package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const trustEnvUsage = "usage: gentle-ai trust env <up|down> --cwd <project-root> --feature <name>"

var trustCompose = func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	return cmd.CombinedOutput()
}

var projectSlugPattern = regexp.MustCompile(`[^a-z0-9]+`)

type trustEnvState struct {
	Schema  string `json:"schema"`
	Feature string `json:"feature"`
	Project string `json:"project"`
	Compose string `json:"compose"`
	// Files are every compose file of the project: the app's, then the
	// generated dependencies file. Older states only have Compose.
	Files []string          `json:"files,omitempty"`
	Ports map[string]string `json:"ports"`
}

func (s trustEnvState) composeFiles() []string {
	if len(s.Files) > 0 {
		return s.Files
	}
	if s.Compose != "" {
		return []string{s.Compose}
	}
	return nil
}

func composeFileArgs(files []string) []string {
	var args []string
	for _, f := range files {
		args = append(args, "-f", f)
	}
	return args
}

func runTrustEnv(args []string, stdout io.Writer) error {
	if len(args) != 6 || (args[1] != "up" && args[1] != "down") || args[2] != "--cwd" || strings.TrimSpace(args[3]) == "" || args[4] != "--feature" || !trust.ValidFeatureName(args[5]) {
		return errors.New(trustEnvUsage + " (feature: lowercase letters, digits and dashes)")
	}
	root, err := trustProjectRoot(args[3])
	if err != nil {
		return err
	}
	if args[1] == "up" {
		return trustEnvUp(root, args[5], stdout)
	}
	return trustEnvDown(root, args[5], stdout)
}

func trustStateDir(root string) (string, error) {
	dir, err := gitOutput(root, "rev-parse", "--git-path", "gentle-ai/trust")
	if err != nil {
		return "", fmt.Errorf("trust: resolve git directory: %w; rerun 'gentle-ai trust status --cwd %s'", err, root)
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	return dir, nil
}

func trustEnvStatePath(root, feature string) (string, error) {
	dir, err := trustStateDir(root)
	return filepath.Join(dir, "env", feature+".json"), err
}

func readTrustEnvState(root, feature string) (trustEnvState, bool, error) {
	path, err := trustEnvStatePath(root, feature)
	if err != nil {
		return trustEnvState{}, false, err
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return trustEnvState{}, false, nil
	}
	if err != nil {
		return trustEnvState{}, false, fmt.Errorf("trust env: read %s: %w; rerun 'gentle-ai trust env down --cwd %s --feature %s'", path, err, root, feature)
	}
	var state trustEnvState
	if err := json.Unmarshal(content, &state); err != nil {
		return trustEnvState{}, false, fmt.Errorf("trust env: parse %s: %w; remove it and rerun 'gentle-ai trust env up --cwd %s --feature %s'", path, err, root, feature)
	}
	return state, true, nil
}

// trustEnvProject names the Compose project after the repository folder, a
// short hash of its path (two clones with the same folder name never share a
// project), and the feature.
func trustEnvProject(root, feature string) string {
	slug := strings.Trim(projectSlugPattern.ReplaceAllString(strings.ToLower(filepath.Base(root)), "-"), "-")
	if slug == "" {
		slug = "project"
	}
	sum := sha256.Sum256([]byte(root))
	suffix := "-" + hex.EncodeToString(sum[:])[:6] + "-" + feature
	if limit := 63 - len("gtrust-") - len(suffix); len(slug) > limit {
		slug = strings.TrimRight(slug[:limit], "-")
	}
	return "gtrust-" + slug + suffix
}

// freePorts holds every listener until all ports are chosen, so no two
// variables get the same port. Another process can still take a port before
// Compose binds it; then up fails and removes the partial project.
func freePorts(names []string) (map[string]string, error) {
	ports := map[string]string{}
	var listeners []net.Listener
	defer func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}()
	for _, name := range names {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("allocate a port for %s: %w", name, err)
		}
		listeners = append(listeners, listener)
		ports[name] = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	}
	return ports, nil
}

// composeDown removes the project with its compose file when it still exists,
// so named volumes are removed too. Without the file it removes the project by
// name from an empty directory, so no other compose file is loaded instead.
func composeDown(root string, state trustEnvState) ([]byte, error) {
	files := state.composeFiles()
	usable := len(files) > 0
	for _, f := range files {
		if info, err := os.Stat(f); err != nil || !info.Mode().IsRegular() {
			usable = false
		}
	}
	if usable {
		args := append(append([]string{"compose", "-p", state.Project}, composeFileArgs(files)...), "down", "-v", "--remove-orphans")
		return trustCompose(context.Background(), root, trustEnvVars(state), args...)
	}
	empty, err := os.MkdirTemp("", "gtrust-down-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(empty)
	return trustCompose(context.Background(), empty, trustEnvVars(state), "compose", "-p", state.Project, "down", "-v", "--remove-orphans")
}

func trustEnvVars(state trustEnvState) []string {
	vars := []string{"TRUST_FEATURE=" + state.Feature}
	for _, key := range sortedKeys(state.Ports) {
		vars = append(vars, key+"="+state.Ports[key])
	}
	return vars
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func trustEnvUp(root, feature string, stdout io.Writer) error {
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled || !cfg.Environment.Defined() {
		return fmt.Errorf("trust env: no environment.compose or environment.dependencies in %s; add them and rerun 'gentle-ai trust env up --cwd %s --feature %s'", trust.ConfigRelPath, root, feature)
	}
	if _, up, err := readTrustEnvState(root, feature); err != nil || up {
		if err != nil {
			return err
		}
		return fmt.Errorf("trust env: %s is already up; run 'gentle-ai trust env down --cwd %s --feature %s' first", feature, root, feature)
	}
	state := trustEnvState{
		Schema:  "gentle-ai.trust-env/v1",
		Feature: feature,
		Project: trustEnvProject(root, feature),
	}
	if cfg.Environment.Compose != "" {
		state.Compose = filepath.Join(root, filepath.FromSlash(cfg.Environment.Compose))
		state.Files = append(state.Files, state.Compose)
	}
	deps, err := writeTrustDepsCompose(root, feature, cfg.Environment)
	if err != nil {
		return err
	}
	if deps != "" {
		state.Files = append(state.Files, deps)
	}
	ports, err := freePorts(cfg.Environment.PortVars())
	if err != nil {
		return fmt.Errorf("trust env: %w; rerun 'gentle-ai trust env up --cwd %s --feature %s'", err, root, feature)
	}
	state.Ports = ports
	upArgs := append(append([]string{"compose", "-p", state.Project}, composeFileArgs(state.Files)...), "up", "-d", "--wait", "--build")
	if out, err := trustCompose(context.Background(), root, trustEnvVars(state), upArgs...); err != nil {
		_, _ = composeDown(root, state)
		return fmt.Errorf("trust env: docker compose up failed: %w\n%s\nthe partial environment was removed; fix it and rerun 'gentle-ai trust env up --cwd %s --feature %s'", err, strings.TrimSpace(string(out)), root, feature)
	}
	// Ctrl-C while the stubs start must still reach the composeDown below.
	waitCtx, stopWait := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = waitForTrustStubs(waitCtx, cfg.Environment, state.Ports)
	stopWait()
	if err != nil {
		_, _ = composeDown(root, state)
		return fmt.Errorf("trust env: %w; the environment was removed; check the stub's logs and rerun 'gentle-ai trust env up --cwd %s --feature %s'", err, root, feature)
	}
	if err := writeTrustEnvState(root, state); err != nil {
		if _, downErr := composeDown(root, state); downErr != nil {
			return fmt.Errorf("%w; removing the started project also failed: %v; run 'docker compose -p %s down -v'", err, downErr, state.Project)
		}
		return fmt.Errorf("%w; the started project was removed; fix it and rerun 'gentle-ai trust env up --cwd %s --feature %s'", err, root, state.Feature)
	}
	_, _ = fmt.Fprintf(stdout, "trust env: %s up as %s\n", feature, state.Project)
	for _, key := range sortedKeys(state.Ports) {
		_, _ = fmt.Fprintf(stdout, "  %s=%s\n", key, state.Ports[key])
	}
	return nil
}

func writeTrustEnvState(root string, state trustEnvState) error {
	path, err := trustEnvStatePath(root, state.Feature)
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(state, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = os.WriteFile(path, append(encoded, '\n'), 0o644)
	}
	if err != nil {
		return fmt.Errorf("trust env: record %s: %w; run 'gentle-ai trust env down --cwd %s --feature %s' and retry", path, err, root, state.Feature)
	}
	return nil
}

func trustEnvDown(root, feature string, stdout io.Writer) error {
	state, up, err := readTrustEnvState(root, feature)
	if err != nil {
		return err
	}
	if !up {
		_, _ = fmt.Fprintf(stdout, "trust env: %s is not up\n", feature)
		return nil
	}
	if out, err := composeDown(root, state); err != nil {
		return fmt.Errorf("trust env: docker compose down failed: %w\n%s\nrerun 'gentle-ai trust env down --cwd %s --feature %s'", err, strings.TrimSpace(string(out)), root, feature)
	}
	path, err := trustEnvStatePath(root, feature)
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil {
		return fmt.Errorf("trust env: remove %s state: %w; rerun 'gentle-ai trust env down --cwd %s --feature %s'", feature, err, root, feature)
	}
	_, _ = fmt.Fprintf(stdout, "trust env: %s down\n", feature)
	return nil
}

type trustRunReport struct {
	Schema  string `json:"schema"`
	Feature string `json:"feature"`
	// Commit and Dirty say what code the run tested: HEAD, plus whether the
	// working tree had uncommitted or untracked changes.
	Commit      string               `json:"commit,omitempty"`
	Dirty       bool                 `json:"dirty,omitempty"`
	Passed      bool                 `json:"passed"`
	Interrupted bool                 `json:"interrupted,omitempty"`
	Artifacts   string               `json:"artifacts"`
	Results     []trust.DriverResult `json:"results"`
}

func runTrustRun(root, feature string, jsonOutput bool, stdout io.Writer) error {
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled || len(cfg.Drivers) == 0 {
		return fmt.Errorf("trust run: no drivers in %s; add drivers and rerun 'gentle-ai trust run --cwd %s --feature %s'", trust.ConfigRelPath, root, feature)
	}
	state := trustEnvState{Feature: feature, Ports: map[string]string{}}
	if cfg.Environment.Defined() {
		current, up, err := readTrustEnvState(root, feature)
		if err != nil {
			return err
		}
		if !up {
			return fmt.Errorf("trust run: the %s environment is not up; run 'gentle-ai trust env up --cwd %s --feature %s' first", feature, root, feature)
		}
		state = current
	}
	env := map[string]string{}
	for _, kv := range trustEnvVars(state) {
		key, value, _ := strings.Cut(kv, "=")
		env[key] = value
	}
	stateDir, err := trustStateDir(root)
	if err != nil {
		return err
	}
	artifacts := filepath.Join(stateDir, "runs", feature, time.Now().UTC().Format(trustRunTimeLayout))
	report := trustRunReport{Schema: "gentle-ai.trust-run/v1", Feature: feature, Passed: true, Artifacts: artifacts}
	// Record what the drivers test, so evidence can tie this run to a commit.
	if head, err := gitOutput(root, "rev-parse", "HEAD"); err == nil {
		report.Commit = strings.TrimSpace(head)
	}
	if status, err := gitOutput(root, "status", "--porcelain"); err != nil || strings.TrimSpace(status) != "" {
		report.Dirty = true
	}
	failed := 0
	// Drivers run in their own process groups, so the terminal's Ctrl-C does
	// not reach them; forward it by cancelling their context.
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	// After the first interrupt, restore the default handling so a second
	// Ctrl-C stops gentle-ai even while a driver is still cleaning up.
	go func() {
		<-ctx.Done()
		stopSignals()
	}()
	scenariosFor := func(ctx context.Context, spec trust.DriverSpec) error {
		if !trustUsesScenarios(cfg) {
			return nil
		}
		return selectTrustScenarios(ctx, root, feature, cfg, state.Ports, spec.Scenarios)
	}
	interrupted := false
	for _, spec := range cfg.Drivers {
		if ctx.Err() != nil {
			interrupted = true
			break
		}
		var result trust.DriverResult
		if err := scenariosFor(ctx, spec); err != nil {
			result = trust.DriverResult{Name: spec.Name, Kind: spec.Kind, Detail: err.Error(), Scenarios: spec.Scenarios}
		} else {
			result = trust.RunDriver(ctx, trust.RunRequest{Root: root, ArtifactDir: artifacts, Env: env, Spec: spec})
			result.Scenarios = spec.Scenarios
		}
		report.Results = append(report.Results, result)
		if !result.Passed {
			failed++
			report.Passed = false
		}
		if !jsonOutput {
			if result.Passed {
				_, _ = fmt.Fprintf(stdout, "PASS %s (%s) %.1fs\n", result.Name, result.Kind, result.Seconds)
			} else {
				_, _ = fmt.Fprintf(stdout, "FAIL %s (%s): %s\n", result.Name, result.Kind, result.Detail)
			}
		}
	}
	if trustUsesScenarios(cfg) {
		resetTrustStubs(root, feature, cfg, state.Ports, stdout)
	}
	if interrupted || ctx.Err() != nil {
		interrupted = true
		report.Interrupted = true
		report.Passed = false
	}
	encoded, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return fmt.Errorf("trust run: create %s: %w; rerun 'gentle-ai trust run --cwd %s --feature %s'", artifacts, err, root, feature)
	}
	if err := os.WriteFile(filepath.Join(artifacts, "report.json"), append(encoded, '\n'), 0o644); err != nil {
		return fmt.Errorf("trust run: write report: %w; rerun 'gentle-ai trust run --cwd %s --feature %s'", err, root, feature)
	}
	if jsonOutput {
		compact, _ := json.Marshal(report)
		_, _ = fmt.Fprintf(stdout, "%s\n", compact)
	} else {
		_, _ = fmt.Fprintf(stdout, "artifacts: %s\n", artifacts)
	}
	if interrupted {
		return fmt.Errorf("trust run: interrupted after %d of %d drivers; drivers were stopped; rerun 'gentle-ai trust run --cwd %s --feature %s'", len(report.Results), len(cfg.Drivers), root, feature)
	}
	if failed > 0 {
		return fmt.Errorf("trust run: %d of %d drivers failed; fix the feature and rerun 'gentle-ai trust run --cwd %s --feature %s'", failed, len(cfg.Drivers), root, feature)
	}
	return nil
}
