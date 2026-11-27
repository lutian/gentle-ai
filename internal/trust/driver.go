package trust

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// DriverCommand runs an arbitrary command against the feature environment.
const DriverCommand = "command"

var (
	portVarPattern    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	driverNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

// Environment describes the per-feature Docker Compose environment.
type Environment struct {
	Compose string   `yaml:"compose,omitempty"`
	Ports   []string `yaml:"ports,omitempty"`
	// Dependencies run next to the application in the same compose project.
	Dependencies []Dependency `yaml:"dependencies,omitempty"`
}

// Defined reports whether the project has an environment to start.
func (e Environment) Defined() bool { return e.Compose != "" || len(e.Dependencies) > 0 }

// DriverSpec configures one verification driver.
type DriverSpec struct {
	Name string   `yaml:"name"`
	Kind string   `yaml:"kind"`
	Run  []string `yaml:"run,omitempty"`
	App  string   `yaml:"app,omitempty"`
	Flow string   `yaml:"flow,omitempty"`
	AVD  string   `yaml:"avd,omitempty"`
	Task string   `yaml:"task,omitempty"`
	APK  string   `yaml:"apk,omitempty"`
	// Artifacts are project-relative globs (** allowed) of evidence the
	// command writes, such as screenshots or videos; they are copied into the
	// run's artifact folder after the command, whether it passed or not.
	Artifacts []string `yaml:"artifacts,omitempty"`
	// Timeout is a Go duration; the driver is stopped and fails after it.
	Timeout string `yaml:"timeout,omitempty"`
	// Scenarios picks, per recordings dependency, the scenario folder whose
	// mappings are loaded on top of the default ones while this driver runs.
	Scenarios map[string]string `yaml:"scenarios,omitempty"`
}

// DefaultDriverTimeout bounds a driver that sets no timeout.
const DefaultDriverTimeout = 30 * time.Minute

// RunTimeout is how long the driver may run before it is stopped.
func (d DriverSpec) RunTimeout() time.Duration { return d.timeout() }

func (d DriverSpec) timeout() time.Duration {
	if value, err := time.ParseDuration(d.Timeout); err == nil && value > 0 {
		return value
	}
	return DefaultDriverTimeout
}

// Validate checks the environment shape without touching the filesystem.
func (e Environment) Validate() error {
	if e.Compose == "" {
		if len(e.Ports) > 0 {
			return fmt.Errorf("environment.ports needs environment.compose")
		}
		return validateDependencies(e.Dependencies, nil)
	}
	if !isProjectRelative(e.Compose) {
		return fmt.Errorf("environment.compose: %q must be a project-relative file", e.Compose)
	}
	seen := map[string]bool{}
	for _, port := range e.Ports {
		if !portVarPattern.MatchString(port) {
			return fmt.Errorf("environment.ports: %q must be an environment variable name like TRUST_API_PORT", port)
		}
		if seen[port] {
			return fmt.Errorf("environment.ports: duplicate %q", port)
		}
		seen[port] = true
	}
	return validateDependencies(e.Dependencies, e.Ports)
}

func validateDrivers(drivers []DriverSpec) error {
	seen := map[string]bool{}
	for _, d := range drivers {
		if !driverNamePattern.MatchString(d.Name) {
			return fmt.Errorf("drivers: name %q must be lowercase letters, digits and dashes", d.Name)
		}
		if seen[d.Name] {
			return fmt.Errorf("drivers: duplicate name %q", d.Name)
		}
		seen[d.Name] = true
		if d.Timeout != "" {
			if value, err := time.ParseDuration(d.Timeout); err != nil || value <= 0 {
				return fmt.Errorf("drivers: %s timeout %q must be a positive duration such as 90s or 10m", d.Name, d.Timeout)
			}
		}
		if err := validateDriverFields(d); err != nil {
			return err
		}
	}
	return nil
}

// driverFields lists, per newer kind, the fields a driver must set and the
// ones it may set; command and android keep their original rules and messages.
var driverFields = map[string]struct{ required, optional []string }{
	DriverCommand:    {},
	DriverAndroid:    {},
	DriverHTTP:       {required: []string{"flow"}},
	DriverPlaywright: {required: []string{"app", "flow"}},
}

// driverKinds keeps the order unknown-kind errors list them in.
var driverKinds = []string{DriverCommand, DriverAndroid, DriverHTTP, DriverPlaywright}

var driverFieldHelp = map[string]map[string]string{
	DriverHTTP:       {"flow": "flow (a YAML file of HTTP steps)"},
	DriverPlaywright: {"app": "app (the folder with the project's package.json)", "flow": "flow (the Playwright spec file)"},
}

func validateDriverFields(d DriverSpec) error {
	fields, known := driverFields[d.Kind]
	if !known {
		return fmt.Errorf("drivers: %s has unknown kind %q (known: %s)", d.Name, d.Kind, strings.Join(driverKinds, ", "))
	}
	set := map[string]bool{"run": len(d.Run) > 0, "app": d.App != "", "flow": d.Flow != "", "avd": d.AVD != "", "task": d.Task != "", "apk": d.APK != "", "artifacts": len(d.Artifacts) > 0}
	switch d.Kind {
	case DriverCommand:
		if !set["run"] {
			return fmt.Errorf("drivers: %s needs run (the command and its arguments)", d.Name)
		}
		if set["app"] || set["flow"] || set["avd"] || set["task"] || set["apk"] {
			return fmt.Errorf("drivers: %s sets app, flow, avd, task or apk, which are only for android drivers", d.Name)
		}
		return validateArtifactGlobs(d.Name, d.Artifacts)
	case DriverAndroid:
		if !set["app"] {
			return fmt.Errorf("drivers: %s needs app (the Gradle project folder)", d.Name)
		}
		if !set["flow"] {
			return fmt.Errorf("drivers: %s needs flow (a Maestro flow file)", d.Name)
		}
		if !isProjectRelative(d.App) || !isProjectRelative(d.Flow) || (d.APK != "" && strings.HasPrefix(path.Clean(d.APK), "..")) {
			return fmt.Errorf("drivers: %s app, flow and apk must be project-relative", d.Name)
		}
		if set["run"] {
			return fmt.Errorf("drivers: %s sets run, which is only for command drivers", d.Name)
		}
		if set["artifacts"] {
			return fmt.Errorf("drivers: %s sets artifacts, which is only for command drivers", d.Name)
		}
		return nil
	}
	allowed := map[string]bool{}
	for _, field := range fields.required {
		allowed[field] = true
		if !set[field] {
			return fmt.Errorf("drivers: %s needs %s", d.Name, driverFieldHelp[d.Kind][field])
		}
	}
	for _, field := range fields.optional {
		allowed[field] = true
	}
	for _, field := range []string{"run", "app", "flow", "avd", "task", "apk", "artifacts"} {
		if set[field] && !allowed[field] {
			return fmt.Errorf("drivers: %s: %s drivers do not use %s; remove it", d.Name, d.Kind, field)
		}
	}
	appAtRoot := d.App != "" && path.Clean(d.App) == "."
	if (d.App != "" && !appAtRoot && !isProjectRelative(d.App)) || (d.Flow != "" && !isProjectRelative(d.Flow)) {
		return fmt.Errorf("drivers: %s app and flow must be project-relative (app may be . for the project root)", d.Name)
	}
	return nil
}

func isProjectRelative(p string) bool {
	if p == "" || path.IsAbs(p) || filepath.IsAbs(p) {
		return false
	}
	clean := path.Clean(p)
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

// RunRequest is what a driver receives for one run.
type RunRequest struct {
	Root        string
	ArtifactDir string
	Env         map[string]string
	Spec        DriverSpec
}

// DriverResult is the outcome of one driver run.
type DriverResult struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Passed    bool     `json:"passed"`
	Detail    string   `json:"detail,omitempty"`
	Artifacts []string `json:"artifacts"`
	Seconds   float64  `json:"seconds"`
	// Scenarios are the stub scenarios the driver ran against.
	Scenarios map[string]string `json:"scenarios,omitempty"`
}

// Driver drives the application the way a person would and reports whether
// the expected results were observed.
type Driver interface {
	Run(ctx context.Context, req RunRequest) DriverResult
}

var drivers = map[string]Driver{DriverCommand: commandDriver{}, DriverAndroid: androidDriver{}, DriverHTTP: httpDriver{}, DriverPlaywright: playwrightDriver{}}

// RunDriver dispatches the request to the driver registered for its kind.
func RunDriver(ctx context.Context, req RunRequest) DriverResult {
	start := time.Now()
	driver, ok := drivers[req.Spec.Kind]
	var result DriverResult
	if !ok {
		result = DriverResult{Detail: fmt.Sprintf("unknown driver kind %q", req.Spec.Kind)}
	} else if err := os.MkdirAll(req.ArtifactDir, 0o755); err != nil {
		result = DriverResult{Detail: fmt.Sprintf("create artifact directory: %v", err)}
	} else {
		limit := req.Spec.timeout()
		runCtx, cancel := context.WithTimeout(ctx, limit)
		result = driver.Run(runCtx, req)
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			result.Passed = false
			detail := fmt.Sprintf("timed out after %s", limit)
			if result.Detail != "" {
				detail += ": " + result.Detail
			}
			result.Detail = detail
		}
		cancel()
	}
	result.Name, result.Kind = req.Spec.Name, req.Spec.Kind
	if result.Artifacts == nil {
		result.Artifacts = []string{}
	}
	result.Seconds = time.Since(start).Seconds()
	return result
}

type commandDriver struct{}

func (commandDriver) Run(ctx context.Context, req RunRequest) DriverResult {
	logPath := filepath.Join(req.ArtifactDir, req.Spec.Name+".log")
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, req.Spec.Run[0], req.Spec.Run[1:]...)
	cmd.Dir = req.Root
	cmd.Env = os.Environ()
	for key, value := range req.Env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.Stdout, cmd.Stderr = &output, &output
	killProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	started := time.Now().Add(-time.Second)
	runErr := cmd.Run()
	reapProcessGroup(cmd)
	collected := collectArtifacts(req.Root, req.ArtifactDir, filepath.Join(req.ArtifactDir, req.Spec.Name+"-artifacts"), req.Spec.Artifacts, started, &output)
	result := DriverResult{Passed: runErr == nil, Artifacts: append([]string{logPath}, collected...)}
	if runErr != nil {
		result.Detail = runErr.Error()
	}
	if err := os.WriteFile(logPath, output.Bytes(), 0o644); err != nil {
		return DriverResult{Detail: fmt.Sprintf("write %s: %v", logPath, err)}
	}
	return result
}

// ValidFeatureName reports whether name can label a feature environment.
func ValidFeatureName(name string) bool {
	return driverNamePattern.MatchString(name)
}
