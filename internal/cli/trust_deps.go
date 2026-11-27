package cli

import (
	"fmt"
	"os"
	"path"
	"path/filepath"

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
		if content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(env.Compose))); err == nil {
			var app struct {
				Services map[string]any `yaml:"services"`
			}
			if yaml.Unmarshal(content, &app) == nil {
				for name := range app.Services {
					appServices[name] = true
				}
			}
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
				Ports:   []string{port + ":4010"},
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
				Ports:   []string{port + ":8080"},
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
