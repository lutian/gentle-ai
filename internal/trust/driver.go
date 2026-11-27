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
	"sort"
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
}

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
}

// DefaultDriverTimeout bounds a driver that sets no timeout.
const DefaultDriverTimeout = 30 * time.Minute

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
		return nil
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
	return nil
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

// driverFields lists, per kind, the fields a driver must set and the ones it
// may set; any other field is a mistake worth reporting.
var driverFields = map[string]struct{ required, optional []string }{
	DriverCommand:    {required: []string{"run"}, optional: []string{"artifacts"}},
	DriverAndroid:    {required: []string{"app", "flow"}, optional: []string{"avd", "task", "apk"}},
	DriverHTTP:       {required: []string{"flow"}},
	DriverPlaywright: {required: []string{"app", "flow"}},
}

var driverFieldHelp = map[string]string{
	"run":  "run (the command and its arguments)",
	"app":  "app (the project folder)",
	"flow": "flow (the file the driver runs)",
}

func validateDriverFields(d DriverSpec) error {
	fields, known := driverFields[d.Kind]
	if !known {
		kinds := make([]string, 0, len(driverFields))
		for kind := range driverFields {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		return fmt.Errorf("drivers: %s has unknown kind %q (known: %s)", d.Name, d.Kind, strings.Join(kinds, ", "))
	}
	set := map[string]bool{"run": len(d.Run) > 0, "app": d.App != "", "flow": d.Flow != "", "avd": d.AVD != "", "task": d.Task != "", "apk": d.APK != "", "artifacts": len(d.Artifacts) > 0}
	allowed := map[string]bool{}
	for _, field := range fields.required {
		allowed[field] = true
		if !set[field] {
			return fmt.Errorf("drivers: %s needs %s", d.Name, driverFieldHelp[field])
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
	if err := validateArtifactGlobs(d.Name, d.Artifacts); err != nil {
		return err
	}
	if d.APK != "" && strings.HasPrefix(path.Clean(d.APK), "..") {
		return fmt.Errorf("drivers: %s apk must be project-relative", d.Name)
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
