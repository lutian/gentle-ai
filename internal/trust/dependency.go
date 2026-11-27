package trust

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Dependency kinds: a real service from a pinned image, or an HTTP stub
// from an OpenAPI contract or from recorded responses.
const (
	DependencyImage      = "image"
	DependencyOpenAPI    = "openapi"
	DependencyRecordings = "recordings"
)

// Pinned stub images, so every environment runs the same stub servers.
const (
	PrismImage    = "stoplight/prism:5.14.2"
	WireMockImage = "wiremock/wiremock:3.9.2"
)

// Dependency is a service the application needs while drivers run. Data
// stores and anything the change touches run real from Image; HTTP services
// owned elsewhere run as stubs from OpenAPI or Recordings (with OpenAPI as
// their contract when both are set).
type Dependency struct {
	Name string `yaml:"name"`
	// Port names the environment variable that holds the free host port.
	Port          string            `yaml:"port"`
	Image         string            `yaml:"image,omitempty"`
	ContainerPort int               `yaml:"container_port,omitempty"`
	Env           map[string]string `yaml:"env,omitempty"`
	Mounts        []Mount           `yaml:"mounts,omitempty"`
	// Healthcheck is the command compose runs to tell the service is ready.
	Healthcheck []string `yaml:"healthcheck,omitempty"`
	OpenAPI     string   `yaml:"openapi,omitempty"`
	Recordings  string   `yaml:"recordings,omitempty"`
}

// Mount puts a project folder or file, such as seed data, into the container.
type Mount struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
}

// Kind says how the dependency runs.
func (d Dependency) Kind() string {
	switch {
	case d.Image != "":
		return DependencyImage
	case d.Recordings != "":
		return DependencyRecordings
	default:
		return DependencyOpenAPI
	}
}

// PortVars lists the environment's port variables, compose ports first.
func (e Environment) PortVars() []string {
	vars := append([]string{}, e.Ports...)
	for _, d := range e.Dependencies {
		vars = append(vars, d.Port)
	}
	return vars
}

// imageTagPattern matches a reference that ends in a tag; the tag follows the
// last ':' after the last '/', so registry ports are not mistaken for tags.
var imageTagPattern = regexp.MustCompile(`^[^@]+:([A-Za-z0-9_][A-Za-z0-9._-]{0,127})$`)

func imagePinned(ref string) bool {
	if strings.Contains(ref, "@sha256:") {
		return true
	}
	last := ref[strings.LastIndex(ref, "/")+1:]
	match := imageTagPattern.FindStringSubmatch(last)
	return match != nil && match[1] != "latest"
}

func validateDependencies(deps []Dependency, ports []string) error {
	usedPorts := map[string]bool{}
	for _, p := range ports {
		usedPorts[p] = true
	}
	names := map[string]bool{}
	for _, d := range deps {
		if !driverNamePattern.MatchString(d.Name) {
			return fmt.Errorf("environment.dependencies: dependency name %q must be lowercase letters, digits and dashes", d.Name)
		}
		if names[d.Name] {
			return fmt.Errorf("environment.dependencies: duplicate dependency name %q", d.Name)
		}
		names[d.Name] = true
		fail := func(format string, args ...any) error {
			return fmt.Errorf("environment.dependencies: dependency %s: %s", d.Name, fmt.Sprintf(format, args...))
		}
		if !portVarPattern.MatchString(d.Port) {
			return fail("port %q must be an environment variable name like TRUST_%s_PORT", d.Port, strings.ToUpper(strings.ReplaceAll(d.Name, "-", "_")))
		}
		if usedPorts[d.Port] {
			return fmt.Errorf("environment.dependencies: port %s is used twice; give each service its own port variable", d.Port)
		}
		usedPorts[d.Port] = true
		stub := d.OpenAPI != "" || d.Recordings != ""
		switch {
		case d.Image == "" && !stub:
			return fail("needs image, openapi or recordings")
		case d.Image != "" && stub:
			return fail("image runs a real service, so it cannot also set openapi or recordings")
		case d.Image != "":
			if !imagePinned(d.Image) {
				return fail("pin the image to a version or digest, such as postgres:16.4, so every run starts the same service")
			}
			if d.ContainerPort < 1 || d.ContainerPort > 65535 {
				return fail("needs container_port, the port the image listens on")
			}
			for key := range d.Env {
				if !portVarPattern.MatchString(strings.ToUpper(key)) || strings.ContainsAny(key, "-. ") {
					return fail("env name %s must be letters, digits and underscores", key)
				}
			}
			for _, m := range d.Mounts {
				if !isProjectRelative(m.From) {
					return fail("mount source %s must be project-relative", m.From)
				}
				if !path.IsAbs(m.To) {
					return fail("mount target %s must be an absolute path in the container", m.To)
				}
			}
		default:
			if d.ContainerPort != 0 || len(d.Env) > 0 || len(d.Mounts) > 0 || len(d.Healthcheck) > 0 {
				return fail("container_port, env, mounts and healthcheck are only for image dependencies")
			}
			for _, rel := range []string{d.OpenAPI, d.Recordings} {
				if rel != "" && !isProjectRelative(rel) {
					return fail("openapi and recordings must be project-relative")
				}
			}
		}
	}
	return nil
}
