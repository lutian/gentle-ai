package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
	"gopkg.in/yaml.v3"
)

type depsComposeFile struct {
	Services map[string]depsComposeService `yaml:"services"`
}

type depsComposeService struct {
	Image       string             `yaml:"image"`
	Command     []string           `yaml:"command,omitempty"`
	Ports       []string           `yaml:"ports"`
	Environment map[string]string  `yaml:"environment,omitempty"`
	Volumes     []string           `yaml:"volumes,omitempty"`
	Healthcheck *depsComposeHealth `yaml:"healthcheck,omitempty"`
}

type depsComposeHealth struct {
	Test     []string `yaml:"test"`
	Interval string   `yaml:"interval"`
	Timeout  string   `yaml:"timeout"`
	Retries  int      `yaml:"retries"`
}

// writeTrustDepsCompose checks that each dependency can start and writes the
// compose file that runs them next to the app. It returns "" when the
// project declares no dependencies.
func writeTrustDepsCompose(root, feature string, env trust.Environment) (string, error) {
	if len(env.Dependencies) == 0 {
		return "", nil
	}
	rerun := fmt.Sprintf("fix environment.dependencies in %s and rerun 'gentle-ai trust env up --cwd %s --feature %s'", trust.ConfigRelPath, root, feature)
	appServices := map[string]bool{}
	if env.Compose != "" {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(env.Compose)))
		if err != nil {
			return "", fmt.Errorf("trust env: read %s to check the dependency names against its services: %v; fix environment.compose and rerun 'gentle-ai trust env up --cwd %s --feature %s'", env.Compose, err, root, feature)
		}
		var app struct {
			Services map[string]any `yaml:"services"`
		}
		if err := yaml.Unmarshal(content, &app); err != nil {
			return "", fmt.Errorf("trust env: %s is not valid YAML, so the dependency names cannot be checked against its services: %v; fix it and rerun 'gentle-ai trust env up --cwd %s --feature %s'", env.Compose, err, root, feature)
		}
		for name := range app.Services {
			appServices[name] = true
		}
	}
	file := depsComposeFile{Services: map[string]depsComposeService{}}
	for _, d := range env.Dependencies {
		if appServices[d.Name] {
			return "", fmt.Errorf("trust env: dependency %s has the same name as a service in %s, and compose would merge them; rename one and rerun 'gentle-ai trust env up --cwd %s --feature %s'", d.Name, env.Compose, root, feature)
		}
		abs := func(rel string) string { return filepath.Join(root, filepath.FromSlash(path.Clean(rel))) }
		exists := func(rel, what string) error {
			if _, err := os.Stat(abs(rel)); err != nil {
				return fmt.Errorf("trust env: dependency %s: %s %s does not exist; create it or fix environment.dependencies in %s and rerun 'gentle-ai trust env up --cwd %s --feature %s'", d.Name, what, rel, trust.ConfigRelPath, root, feature)
			}
			return nil
		}
		port := "${" + d.Port + "}"
		switch d.Kind() {
		case trust.DependencyImage:
			service := depsComposeService{Image: d.Image, Ports: []string{fmt.Sprintf("%s:%d", port, d.ContainerPort)}, Environment: d.Env}
			for _, m := range d.Mounts {
				if err := exists(m.From, "mount source"); err != nil {
					return "", err
				}
				service.Volumes = append(service.Volumes, abs(m.From)+":"+m.To+":ro")
			}
			if len(d.Healthcheck) > 0 {
				// Checked every 2s for up to a minute, so a database has time to
				// apply its seed before up returns.
				service.Healthcheck = &depsComposeHealth{Test: append([]string{"CMD"}, d.Healthcheck...), Interval: "2s", Timeout: "5s", Retries: 30}
			}
			file.Services[d.Name] = service
		case trust.DependencyOpenAPI:
			if err := exists(d.OpenAPI, "openapi contract"); err != nil {
				return "", err
			}
			contract := abs(d.OpenAPI)
			file.Services[d.Name] = depsComposeService{
				Image:   trust.PrismImage,
				Command: []string{"mock", "-h", "0.0.0.0", "/contract/" + filepath.Base(contract)},
				Ports:   []string{fmt.Sprintf("%s:%d", port, trust.PrismPort)},
				Volumes: []string{filepath.Dir(contract) + ":/contract:ro"},
			}
		case trust.DependencyRecordings:
			if err := exists(d.Recordings, "recordings folder"); err != nil {
				return "", err
			}
			if d.OpenAPI != "" {
				if err := exists(d.OpenAPI, "openapi contract"); err != nil {
					return "", err
				}
			}
			file.Services[d.Name] = depsComposeService{
				Image:   trust.WireMockImage,
				Ports:   []string{fmt.Sprintf("%s:%d", port, trust.WireMockPort)},
				Volumes: []string{abs(d.Recordings) + ":/home/wiremock:ro"},
			}
		}
	}
	encoded, err := yaml.Marshal(file)
	if err != nil {
		return "", fmt.Errorf("trust env: render the dependencies: %w; %s", err, rerun)
	}
	state, err := trustStateDir(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(state, "env", feature+".dependencies.yaml")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("trust env: create %s: %w; rerun 'gentle-ai trust env up --cwd %s --feature %s'", filepath.Dir(target), err, root, feature)
	}
	if err := os.WriteFile(target, encoded, 0o644); err != nil {
		return "", fmt.Errorf("trust env: write %s: %w; rerun 'gentle-ai trust env up --cwd %s --feature %s'", target, err, root, feature)
	}
	return target, nil
}

// trustDependencyLines describes what each dependency ran, for the evidence.
func trustDependencyLines(env trust.Environment) []string {
	var lines []string
	for _, d := range env.Dependencies {
		switch d.Kind() {
		case trust.DependencyImage:
			lines = append(lines, fmt.Sprintf("- %s: real service, image `%s`", d.Name, d.Image))
		case trust.DependencyOpenAPI:
			lines = append(lines, fmt.Sprintf("- %s: stub from the OpenAPI contract `%s`", d.Name, d.OpenAPI))
		case trust.DependencyRecordings:
			line := fmt.Sprintf("- %s: stub from the recordings in `%s`", d.Name, d.Recordings)
			if d.OpenAPI != "" {
				line += fmt.Sprintf(", checked against `%s`", d.OpenAPI)
			} else {
				line += ", with no contract to check them against"
			}
			lines = append(lines, line)
		}
	}
	return lines
}

// trustWaitForStub waits until a stub answers HTTP: compose's --wait only
// waits on healthchecks, the stub images have none, and Docker's port proxy
// accepts connections before the server inside listens, so only an HTTP
// answer (any status) proves it is ready. Tests replace it.
var trustWaitForStub = func(ctx context.Context, name, port string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(90 * time.Second)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, trustStubBaseURL(port)+"/", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			return nil
		}
		if time.Now().After(deadline) {
			// refusal:by-design operator-knowledge: the env up caller wraps this with the rerun command.
			return fmt.Errorf("stub %s did not answer HTTP on port %s within 90s: %v", name, port, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func waitForTrustStubs(ctx context.Context, env trust.Environment, ports map[string]string) error {
	for _, d := range env.Dependencies {
		if d.Kind() != trust.DependencyImage {
			if err := trustWaitForStub(ctx, d.Name, ports[d.Port]); err != nil {
				return err
			}
		}
	}
	return nil
}

// resetTrustStubs puts every recorded stub back on its default mappings after
// a run, even an interrupted one, so a scenario never outlives its driver.
func resetTrustStubs(root, feature string, cfg trust.Config, ports map[string]string, stdout io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := selectTrustScenarios(ctx, root, feature, cfg, ports, nil); err != nil {
		_, _ = fmt.Fprintf(stdout, "warning: %v\n", err)
	}
}

// trustStubBaseURL is where a stub's admin API listens; tests replace it.
var trustStubBaseURL = func(port string) string { return "http://127.0.0.1:" + port }

func trustUsesScenarios(cfg trust.Config) bool {
	for _, d := range cfg.Drivers {
		if len(d.Scenarios) > 0 {
			return true
		}
	}
	return false
}

// selectTrustScenarios resets every recorded stub to its default mappings and
// loads the scenarios the driver picked on top; WireMock answers with the
// most recently added mapping, so a scenario overrides the defaults it repeats.
func selectTrustScenarios(ctx context.Context, root, feature string, cfg trust.Config, ports, scenarios map[string]string) error {
	client := &http.Client{Timeout: 10 * time.Second}
	post := func(base, route string, body []byte) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+route, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			answer, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			// refusal:by-design operator-knowledge: every caller wraps this answer in a message that names the rerun command.
			return fmt.Errorf("POST %s answered %d: %s", route, resp.StatusCode, strings.TrimSpace(string(answer)))
		}
		return nil
	}
	for _, d := range cfg.Environment.Dependencies {
		if d.Kind() != trust.DependencyRecordings {
			continue
		}
		base := trustStubBaseURL(ports[d.Port])
		if err := post(base, "/__admin/mappings/reset", nil); err != nil {
			return fmt.Errorf("stub %s did not reset to its default mappings: %v; fix it and rerun 'gentle-ai trust run --cwd %s --feature %s'", d.Name, err, root, feature)
		}
		scenario := scenarios[d.Name]
		if scenario == "" {
			continue
		}
		rel := path.Join(path.Clean(d.Recordings), trust.ScenarioMappingsDir(scenario))
		dir := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return fmt.Errorf("scenario %s of %s has no folder %s; create it or fix the driver and rerun 'gentle-ai trust run --cwd %s --feature %s'", scenario, d.Name, rel, root, feature)
		}
		var files []string
		if err := filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() && strings.EqualFold(filepath.Ext(p), ".json") {
				files = append(files, p)
			}
			return err
		}); err != nil {
			return fmt.Errorf("scenario %s of %s cannot be read: %v; fix it and rerun 'gentle-ai trust run --cwd %s --feature %s'", scenario, d.Name, err, root, feature)
		}
		sort.Strings(files)
		for _, file := range files {
			content, err := os.ReadFile(file)
			if err != nil {
				return fmt.Errorf("scenario %s of %s cannot be read: %v; fix it and rerun 'gentle-ai trust run --cwd %s --feature %s'", scenario, d.Name, err, root, feature)
			}
			items, err := trust.ParseWireMockMappings(content)
			if err != nil {
				return fmt.Errorf("scenario %s of %s: %s is not a WireMock mapping: %v; fix it and rerun 'gentle-ai trust run --cwd %s --feature %s'", scenario, d.Name, filepath.Base(file), err, root, feature)
			}
			for _, item := range items {
				if err := post(base, "/__admin/mappings", item); err != nil {
					return fmt.Errorf("scenario %s of %s did not load: %v; fix it and rerun 'gentle-ai trust run --cwd %s --feature %s'", scenario, d.Name, err, root, feature)
				}
			}
		}
	}
	return nil
}
