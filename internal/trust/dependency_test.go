package trust

import (
	"strings"
	"testing"
)

const dependenciesOK = `version: 1
enabled: true
environment:
  dependencies:
    - name: postgres
      port: TRUST_PG_PORT
      image: postgres:16.4
      container_port: 5432
      env: {POSTGRES_PASSWORD: trust}
      mounts: [{from: db/seed, to: /docker-entrypoint-initdb.d}]
      healthcheck: [pg_isready, -U, postgres]
    - name: redis
      port: TRUST_REDIS_PORT
      image: redis@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
      container_port: 6379
    - name: bff
      port: TRUST_BFF_PORT
      openapi: contracts/bff.yaml
    - name: payments
      port: TRUST_PAYMENTS_PORT
      openapi: contracts/payments.yaml
      recordings: stubs/payments
`

func TestParseConfigReadsEveryDependencyKind(t *testing.T) {
	cfg, err := ParseConfig([]byte(dependenciesOK))
	if err != nil {
		t.Fatalf("ParseConfig error = %v", err)
	}
	deps := cfg.Environment.Dependencies
	if len(deps) != 4 || deps[0].Kind() != DependencyImage || deps[2].Kind() != DependencyOpenAPI || deps[3].Kind() != DependencyRecordings {
		t.Fatalf("dependencies = %#v", deps)
	}
	if got := cfg.Environment.PortVars(); strings.Join(got, ",") != "TRUST_PG_PORT,TRUST_REDIS_PORT,TRUST_BFF_PORT,TRUST_PAYMENTS_PORT" {
		t.Fatalf("PortVars = %q", got)
	}
}

func TestParseConfigRejectsInvalidDependencies(t *testing.T) {
	for body, want := range map[string]string{
		"- {name: pg, port: P, image: postgres, container_port: 5432}":        "dependency pg: pin the image to a version or digest, such as postgres:16.4",
		"- {name: pg, port: P, image: postgres:latest, container_port: 5432}": "dependency pg: pin the image to a version or digest",
		"- {name: pg, port: P, image: ghcr.io/o/pg, container_port: 5432}":    "dependency pg: pin the image",
		"- {name: pg, port: P, image: postgres:16.4}":                         "dependency pg: needs container_port, the port the image listens on",
		"- {name: pg, port: P}": "dependency pg: needs image, openapi or recordings",
		"- {name: pg, port: P, image: postgres:16.4, container_port: 5432, openapi: a.yaml}":                 "dependency pg: image runs a real service, so it cannot also set openapi or recordings",
		"- {name: bff, port: P, openapi: a.yaml, container_port: 80}":                                        "dependency bff: container_port, env, mounts and healthcheck are only for image dependencies",
		"- {name: bff, port: P, openapi: ../a.yaml}":                                                         "dependency bff: openapi and recordings must be project-relative",
		"- {name: pg, port: P, image: postgres:16.4, container_port: 5432, mounts: [{from: db, to: seed}]}":  "dependency pg: mount target seed must be an absolute path in the container",
		"- {name: pg, port: P, image: postgres:16.4, container_port: 5432, mounts: [{from: ../db, to: /x}]}": "dependency pg: mount source ../db must be project-relative",
		"- {name: pg, port: P, image: postgres:16.4, container_port: 5432, env: {bad-key: x}}":               "dependency pg: env name bad-key",
		"- {name: Bad, port: P, openapi: a.yaml}":                                                            "dependency name \"Bad\" must be lowercase letters, digits and dashes",
		"- {name: bff, port: lower, openapi: a.yaml}":                                                        "dependency bff: port \"lower\" must be an environment variable name like TRUST_BFF_PORT",
		"- {name: a, port: P, openapi: a.yaml}\n    - {name: a, port: Q, openapi: b.yaml}":                   "duplicate dependency name \"a\"",
		"- {name: a, port: P, openapi: a.yaml}\n    - {name: b, port: P, openapi: b.yaml}":                   "port P is used twice",
	} {
		config := "version: 1\nenabled: true\nenvironment:\n  dependencies:\n    " + body + "\n"
		if _, err := ParseConfig([]byte(config)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("dependencies %q: err = %v, want %q", body, err, want)
		}
	}
	shared := "version: 1\nenabled: true\nenvironment:\n  compose: c.yaml\n  ports: [P]\n  dependencies:\n    - {name: a, port: P, openapi: a.yaml}\n"
	if _, err := ParseConfig([]byte(shared)); err == nil || !strings.Contains(err.Error(), "port P is used twice") {
		t.Fatalf("a dependency port that repeats environment.ports: err = %v", err)
	}
}

func TestParseConfigKeepsThePortsRuleForEnvironmentsWithoutCompose(t *testing.T) {
	if _, err := ParseConfig([]byte("version: 1\nenabled: true\nenvironment:\n  ports: [P]\n")); err == nil || err.Error() != ".gentle-ai/trust.yaml: environment.ports needs environment.compose" {
		t.Fatalf("err = %v", err)
	}
}
