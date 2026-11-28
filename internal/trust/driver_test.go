package trust

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseConfigReadsEnvironmentAndDrivers(t *testing.T) {
	cfg, err := ParseConfig([]byte("version: 1\nenabled: true\nenvironment:\n  compose: api/compose.yaml\n  ports: [TRUST_API_PORT]\ndrivers:\n  - name: health\n    kind: command\n    run: [sh, -c, 'curl -fsS http://127.0.0.1:$TRUST_API_PORT/health']\n"))

	if err != nil {
		t.Fatalf("ParseConfig error = %v", err)
	}
	if cfg.Environment.Compose != "api/compose.yaml" || len(cfg.Environment.Ports) != 1 || cfg.Environment.Ports[0] != "TRUST_API_PORT" {
		t.Fatalf("environment = %#v", cfg.Environment)
	}
	if len(cfg.Drivers) != 1 || cfg.Drivers[0].Name != "health" || cfg.Drivers[0].Kind != DriverCommand || len(cfg.Drivers[0].Run) != 3 {
		t.Fatalf("drivers = %#v", cfg.Drivers)
	}
}

func TestParseConfigRejectsInvalidEnvironmentAndDrivers(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"compose escapes root":  {"environment:\n  compose: ../x.yaml\n", "environment.compose"},
		"absolute compose":      {"environment:\n  compose: /x.yaml\n", "environment.compose"},
		"ports without compose": {"environment:\n  ports: [TRUST_API_PORT]\n", "environment.ports needs environment.compose"},
		"bad port name":         {"environment:\n  compose: c.yaml\n  ports: [api-port]\n", `"api-port"`},
		"duplicate port":        {"environment:\n  compose: c.yaml\n  ports: [A, A]\n", "duplicate"},
		"unknown kind":          {"drivers:\n  - name: x\n    kind: robot\n", `unknown kind "robot"`},
		"bad driver name":       {"drivers:\n  - name: Bad Name\n    kind: command\n    run: [true]\n", `"Bad Name"`},
		"duplicate driver":      {"drivers:\n  - name: x\n    kind: command\n    run: [true]\n  - name: x\n    kind: command\n    run: [true]\n", "duplicate"},
		"command without run":   {"drivers:\n  - name: x\n    kind: command\n", "needs run"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseConfig([]byte("version: 1\nenabled: true\n" + tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseConfig error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestCommandDriverPassesEnvironmentAndRecordsItsOutput(t *testing.T) {
	dir := t.TempDir()
	spec := DriverSpec{Name: "echo", Kind: DriverCommand, Run: []string{"sh", "-c", `echo "port=$TRUST_API_PORT feature=$TRUST_FEATURE"`}}

	result := RunDriver(context.Background(), RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Env: map[string]string{"TRUST_API_PORT": "18431", "TRUST_FEATURE": "items"}, Spec: spec})

	if !result.Passed || result.Name != "echo" || result.Kind != DriverCommand {
		t.Fatalf("result = %#v, want a passing echo command", result)
	}
	if len(result.Artifacts) != 1 {
		t.Fatalf("artifacts = %v, want the output log", result.Artifacts)
	}
	log, err := os.ReadFile(result.Artifacts[0])
	if err != nil || string(log) != "port=18431 feature=items\n" {
		t.Fatalf("log = %q, %v", log, err)
	}
}

func TestCommandDriverFailsOnNonZeroExit(t *testing.T) {
	dir := t.TempDir()
	spec := DriverSpec{Name: "fail", Kind: DriverCommand, Run: []string{"sh", "-c", "echo boom >&2; exit 3"}}

	result := RunDriver(context.Background(), RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	if result.Passed || !strings.Contains(result.Detail, "exit status 3") {
		t.Fatalf("result = %#v, want a failure naming the exit status", result)
	}
	log, _ := os.ReadFile(result.Artifacts[0])
	if !strings.Contains(string(log), "boom") {
		t.Fatalf("log = %q, want stderr captured", log)
	}
}

func TestConfigWeakeningReportsRemovedDriversAndEnvironment(t *testing.T) {
	base := Config{Version: 1, Enabled: true,
		Environment: Environment{Compose: "api/compose.yaml"},
		Drivers:     []DriverSpec{{Name: "health", Kind: DriverCommand, Run: []string{"true"}}, {Name: "flow", Kind: DriverCommand, Run: []string{"true"}}},
	}
	current := base
	current.Environment = Environment{}
	current.Drivers = []DriverSpec{{Name: "flow", Kind: DriverCommand, Run: []string{"true", "x"}}}

	var got []string
	for _, v := range ConfigWeakening(base, current) {
		got = append(got, v.Message)
	}

	want := []string{"environment api/compose.yaml removed", "driver health removed", "driver flow changed"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("weakening = %q, want %q", got, want)
	}
}

func TestConfigWeakeningReportsAChangedEnvironment(t *testing.T) {
	base := Config{Version: 1, Enabled: true, Environment: Environment{Compose: "api/compose.yaml"}}
	current := base
	current.Environment = Environment{Compose: "other/compose.yaml"}

	got := ConfigWeakening(base, current)

	if len(got) != 1 || got[0].Message != "environment changed from api/compose.yaml to other/compose.yaml" {
		t.Fatalf("weakening = %#v", got)
	}
	current.Environment = Environment{Compose: "./api/compose.yaml"}
	if got := ConfigWeakening(base, current); len(got) != 0 {
		t.Fatalf("equivalent path reported as weakening: %#v", got)
	}
}

func TestRunDriverStopsADriverThatExceedsItsTimeout(t *testing.T) {
	dir := t.TempDir()
	spec := DriverSpec{Name: "slow", Kind: DriverCommand, Run: []string{"sleep", "5"}, Timeout: "200ms"}

	start := time.Now()
	result := RunDriver(context.Background(), RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	if result.Passed || !strings.Contains(result.Detail, "timed out after 200ms") {
		t.Fatalf("result = %#v, want a timeout failure", result)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("driver ran %s, want it stopped at the timeout", time.Since(start))
	}
}

func TestParseConfigValidatesDriverTimeout(t *testing.T) {
	for body, want := range map[string]string{
		"drivers:\n  - name: a\n    kind: command\n    run: [x]\n    timeout: soon\n": "timeout",
		"drivers:\n  - name: a\n    kind: command\n    run: [x]\n    timeout: -1s\n":  "timeout",
	} {
		if _, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("ParseConfig(%q) error = %v, want %q", body, err, want)
		}
	}
	if _, err := ParseConfig([]byte("version: 1\nenabled: true\ndrivers:\n  - name: a\n    kind: command\n    run: [x]\n    timeout: 90s\n")); err != nil {
		t.Fatalf("ParseConfig error = %v", err)
	}
}

func TestRunDriverTimeoutDoesNotWaitForBackgroundChildren(t *testing.T) {
	dir := t.TempDir()
	spec := DriverSpec{Name: "spawner", Kind: DriverCommand, Run: []string{"sh", "-c", "echo started; sleep 30 & sleep 30"}, Timeout: "200ms"}

	start := time.Now()
	result := RunDriver(context.Background(), RunRequest{Root: dir, ArtifactDir: filepath.Join(dir, "out"), Spec: spec})

	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("driver returned after %s, want it stopped soon after the timeout even with a background child", elapsed)
	}
	if result.Passed || !strings.HasPrefix(result.Detail, "timed out after 200ms") {
		t.Fatalf("result = %#v, want a timeout failure", result)
	}
}

// The per-kind table must not change what configs rejected before the http
// and playwright kinds existed print.
func TestParseConfigKeepsTheExistingDriverMessages(t *testing.T) {
	for body, want := range map[string]string{
		"  - name: a\n    kind: command\n":                                             "drivers: a needs run (the command and its arguments)",
		"  - name: a\n    kind: command\n    run: [x]\n    app: android\n":             "drivers: a sets app, flow, avd, task or apk, which are only for android drivers",
		"  - name: a\n    kind: command\n    run: [x]\n    avd: pixel\n":               "drivers: a sets app, flow, avd, task or apk, which are only for android drivers",
		"  - name: a\n    kind: android\n    flow: f.yaml\n":                           "drivers: a needs app (the Gradle project folder)",
		"  - name: a\n    kind: android\n    app: android\n":                           "drivers: a needs flow (a Maestro flow file)",
		"  - name: a\n    kind: android\n    app: ../android\n    flow: f.yaml\n":      "drivers: a app, flow and apk must be project-relative",
		"  - name: a\n    kind: android\n    app: .\n    flow: f.yaml\n":               "drivers: a app, flow and apk must be project-relative",
		"  - name: a\n    kind: android\n    app: a\n    flow: f\n    apk: ../x.apk\n": "drivers: a app, flow and apk must be project-relative",
		"  - name: a\n    kind: android\n    app: a\n    flow: f\n    run: [x]\n":      "drivers: a sets run, which is only for command drivers",
		"  - name: a\n    kind: robot\n":                                               `drivers: a has unknown kind "robot" (known: command, android, http, playwright)`,
	} {
		_, err := ParseConfig([]byte("version: 1\nenabled: true\ndrivers:\n" + body))
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("ParseConfig(%q) error = %v, want it to end with %q", body, err, want)
		}
	}
}

func TestConfigWeakeningReportsARemovedOrChangedDependency(t *testing.T) {
	pay := Dependency{Name: "pay", Port: "P", OpenAPI: "contracts/pay.yaml", Recordings: "stubs/pay"}
	base := Config{Version: 1, Enabled: true, Environment: Environment{Dependencies: []Dependency{pay}}}

	removed := base
	removed.Environment = Environment{}
	changed := base
	unchecked := pay
	unchecked.OpenAPI = ""
	changed.Environment = Environment{Dependencies: []Dependency{unchecked}}

	if got := ConfigWeakening(base, removed); len(got) != 1 || got[0].Message != "dependency pay removed" {
		t.Fatalf("removed: %#v", got)
	}
	if got := ConfigWeakening(base, changed); len(got) != 1 || got[0].Message != "dependency pay changed" {
		t.Fatalf("changed: %#v", got)
	}
	if got := ConfigWeakening(base, base); len(got) != 0 {
		t.Fatalf("unchanged: %#v", got)
	}
}

func TestConfigWeakeningCountsAnyDependencyEditAsAChange(t *testing.T) {
	pg := Dependency{Name: "pg", Port: "P", Image: "postgres:16.4", ContainerPort: 5432}
	base := Config{Version: 1, Enabled: true, Environment: Environment{Dependencies: []Dependency{pg}}}
	stronger := pg
	stronger.Healthcheck = []string{"pg_isready"}
	current := base
	current.Environment = Environment{Dependencies: []Dependency{stronger}}

	if got := ConfigWeakening(base, current); len(got) != 1 || got[0].Message != "dependency pg changed" {
		t.Fatalf("weakening = %#v; any edit to what the drivers run against is reviewed, like a driver edit", got)
	}
}
