package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
	"gopkg.in/yaml.v3"
)

const trustDeps = `  dependencies:
    - name: postgres
      port: TRUST_PG_PORT
      image: postgres:16.4
      container_port: 5432
      env: {POSTGRES_PASSWORD: trust}
      mounts: [{from: db/seed, to: /docker-entrypoint-initdb.d}]
      healthcheck: [pg_isready, -U, postgres]
    - name: bff
      port: TRUST_BFF_PORT
      openapi: contracts/bff.yaml
    - name: payments
      port: TRUST_PAYMENTS_PORT
      openapi: contracts/payments.yaml
      recordings: stubs/payments
`

func depsProject(t *testing.T, compose bool) string {
	t.Helper()
	root := newTrustGitRoot(t)
	env := "environment:\n"
	if compose {
		writeProjectFile(t, root, "api/compose.yaml", "services:\n  api:\n    image: api:dev\n")
		env += "  compose: api/compose.yaml\n  ports: [TRUST_API_PORT]\n"
	}
	enableTrust(t, root, "version: 1\nenabled: true\n"+env+trustDeps+"drivers:\n  - name: unit\n    kind: command\n    run: [true]\n")
	writeProjectFile(t, root, "db/seed/01.sql", "create table items (id int);\n")
	writeProjectFile(t, root, "contracts/bff.yaml", "openapi: 3.0.3\n")
	writeProjectFile(t, root, "contracts/payments.yaml", "openapi: 3.0.3\n")
	writeProjectFile(t, root, "stubs/payments/mappings/pay.json", "{}\n")
	return root
}

type depsCompose struct {
	Services map[string]struct {
		Image       string            `yaml:"image"`
		Command     []string          `yaml:"command"`
		Ports       []string          `yaml:"ports"`
		Environment map[string]string `yaml:"environment"`
		Volumes     []string          `yaml:"volumes"`
		Healthcheck struct {
			Test []string `yaml:"test"`
		} `yaml:"healthcheck"`
	} `yaml:"services"`
}

func composeFiles(args []string) []string {
	var files []string
	for i, a := range args {
		if a == "-f" && i+1 < len(args) {
			files = append(files, args[i+1])
		}
	}
	return files
}

func TestRunTrustEnvUpStartsTheDependenciesWithoutAnAppCompose(t *testing.T) {
	root := depsProject(t, false)
	calls := fakeCompose(t, "")

	out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items")
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	up := (*calls)[len(*calls)-1]
	files := composeFiles(up.args)
	if len(files) != 1 || !strings.HasSuffix(files[0], filepath.Join("env", "items.dependencies.yaml")) {
		t.Fatalf("compose files = %q", files)
	}
	for _, port := range []string{"TRUST_PG_PORT", "TRUST_BFF_PORT", "TRUST_PAYMENTS_PORT"} {
		if up.env[port] == "" || !strings.Contains(out, port+"="+up.env[port]) {
			t.Fatalf("port %s = %q, output %s", port, up.env[port], out)
		}
	}
	content, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var c depsCompose
	if err := yaml.Unmarshal(content, &c); err != nil {
		t.Fatalf("dependencies compose is not YAML: %v\n%s", err, content)
	}
	pg := c.Services["postgres"]
	if pg.Image != "postgres:16.4" || strings.Join(pg.Ports, ",") != "${TRUST_PG_PORT}:5432" || pg.Environment["POSTGRES_PASSWORD"] != "trust" ||
		strings.Join(pg.Volumes, ",") != filepath.Join(root, "db", "seed")+":/docker-entrypoint-initdb.d:ro" || strings.Join(pg.Healthcheck.Test, " ") != "CMD pg_isready -U postgres" {
		t.Fatalf("postgres service = %#v", pg)
	}
	bff := c.Services["bff"]
	if bff.Image != trust.PrismImage || strings.Join(bff.Command, " ") != "mock -h 0.0.0.0 /contract/bff.yaml" || strings.Join(bff.Ports, ",") != "${TRUST_BFF_PORT}:4010" || strings.Join(bff.Volumes, ",") != filepath.Join(root, "contracts")+":/contract:ro" {
		t.Fatalf("bff service = %#v", bff)
	}
	pay := c.Services["payments"]
	if pay.Image != trust.WireMockImage || strings.Join(pay.Ports, ",") != "${TRUST_PAYMENTS_PORT}:8080" || strings.Join(pay.Volumes, ",") != filepath.Join(root, "stubs", "payments")+":/home/wiremock:ro" {
		t.Fatalf("payments service = %#v", pay)
	}
}

func TestRunTrustEnvAddsTheDependenciesToTheAppCompose(t *testing.T) {
	root := depsProject(t, true)
	calls := fakeCompose(t, "")

	if out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	files := composeFiles((*calls)[len(*calls)-1].args)
	if len(files) != 2 || files[0] != filepath.Join(root, "api", "compose.yaml") || !strings.HasSuffix(files[1], "items.dependencies.yaml") {
		t.Fatalf("up compose files = %q", files)
	}
	if out, err := runTrustCapture("env", "down", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatalf("down: err = %v, output %s", err, out)
	}
	down := (*calls)[len(*calls)-1]
	if got := composeFiles(down.args); strings.Join(got, ",") != strings.Join(files, ",") || !composeHas(down.args, "down") {
		t.Fatalf("down compose files = %q, want %q", got, files)
	}
}

func TestRunTrustEnvRefusesDependenciesItCannotStart(t *testing.T) {
	root := depsProject(t, true)
	writeProjectFile(t, root, "api/compose.yaml", "services:\n  postgres:\n    image: mine\n")
	calls := fakeCompose(t, "")
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err == nil || !strings.Contains(err.Error(), "dependency postgres has the same name as a service in api/compose.yaml") || len(*calls) != 0 {
		t.Fatalf("name clash: err = %v, calls %d", err, len(*calls))
	}

	root = depsProject(t, false)
	if err := os.RemoveAll(filepath.Join(root, "db")); err != nil {
		t.Fatal(err)
	}
	if _, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err == nil || !strings.Contains(err.Error(), "dependency postgres: mount source db/seed does not exist") || len(*calls) != 0 {
		t.Fatalf("missing seed: err = %v, calls %d", err, len(*calls))
	}
}

func TestRunTrustRunUsesAnEnvironmentOfOnlyDependencies(t *testing.T) {
	root := depsProject(t, false)
	fakeCompose(t, "")
	if _, err := runTrustCapture("run", "--cwd", root, "--feature", "items"); err == nil || !strings.Contains(err.Error(), "the items environment is not up") {
		t.Fatalf("before env up: err = %v", err)
	}
	if out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatalf("env up: err = %v, output %s", err, out)
	}
	if out, err := runTrustCapture("run", "--cwd", root, "--feature", "items"); err != nil || !strings.Contains(out, "PASS unit") {
		t.Fatalf("run: err = %v, output %s", err, out)
	}
}

func TestRunTrustEvidenceListsWhatEachDependencyRan(t *testing.T) {
	root := evidenceProject(t)
	content, _ := os.ReadFile(filepath.Join(root, ".gentle-ai", "trust.yaml"))
	enableTrust(t, root, strings.Replace(string(content), "feature_map:", "environment:\n"+trustDeps+"feature_map:", 1))
	writeProjectFile(t, root, "contracts/payments.yaml", "openapi: 3.0.3\npaths:\n  /pay/{id}:\n    get:\n      responses:\n        \"200\": {description: ok}\n")
	writeProjectFile(t, root, "stubs/payments/mappings/pay.json", `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200}}`)
	commitAll(t, root, "add dependencies")
	writeRun(t, root, time.Now().Add(time.Second),
		trust.DriverResult{Name: "items", Kind: trust.DriverHTTP, Passed: true, Scenarios: map[string]string{"payments": "refused"}},
		trust.DriverResult{Name: "web", Kind: trust.DriverPlaywright, Passed: true, Artifacts: []string{"web.webm"}})

	out, err := runEvidence(t, root, "--risk", "Risk: none")
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	body := evidenceFile(t, out)
	for _, want := range []string{
		"| items (scenario payments: refused) | http | PASS |",
		"## Dependencies",
		"- postgres: real service, image `postgres:16.4`",
		"- bff: stub from the OpenAPI contract `contracts/bff.yaml`",
		"- payments: stub from the recordings in `stubs/payments`, checked against `contracts/payments.yaml`",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("evidence is missing %q:\n%s", want, body)
		}
	}
}

func TestRunTrustCIInitStartsAnEnvironmentOfOnlyDependencies(t *testing.T) {
	root := depsProject(t, false)

	_, content, err := runCI(t, root)

	if err != nil || !strings.Contains(content, "gentle-ai trust env up --cwd . --feature ci") || !strings.Contains(content, "gentle-ai trust env down --cwd . --feature ci") {
		t.Fatalf("err = %v, workflow:\n%s", err, content)
	}
}

func TestRunTrustCheckBlocksARecordingThatDriftsFromItsContract(t *testing.T) {
	root := depsProject(t, false)
	writeProjectFile(t, root, "contracts/payments.yaml", "openapi: 3.0.3\ninfo: {title: P, version: \"1\"}\npaths:\n  /pay/{id}:\n    get:\n      responses:\n        \"200\":\n          description: ok\n          content:\n            application/json:\n              schema: {type: object, required: [status], properties: {status: {type: string}}}\n")
	writeProjectFile(t, root, "stubs/payments/mappings/pay.json", `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200, "jsonBody": {"status": "paid"}}}`)
	if out, err := runTrustCapture("check", "--cwd", root); err != nil {
		t.Fatalf("matching recording: err = %v, output %s", err, out)
	}

	writeProjectFile(t, root, "stubs/payments/mappings/pay.json", `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200, "jsonBody": {"state": "paid"}}}`)
	out, err := runTrustCapture("check", "--cwd", root)

	want := "stubs/payments/mappings/pay.json:1 stub-contract-drift: GET /pay/1 -> 200: the body does not match the contract schema for GET /pay/{id}: missing property 'status'"
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("err = %v, output %s, want %q", err, out, want)
	}
}

func TestRunTrustEnvRefusesAnAppComposeItCannotReadForTheNameCheck(t *testing.T) {
	root := depsProject(t, true)
	writeProjectFile(t, root, "api/compose.yaml", "services: [\n")
	calls := fakeCompose(t, "")

	_, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items")

	if err == nil || !strings.Contains(err.Error(), "trust env: api/compose.yaml is not valid YAML, so the dependency names cannot be checked against its services") || len(*calls) != 0 {
		t.Fatalf("err = %v, calls %d", err, len(*calls))
	}
}

func TestRunTrustEnvUpWaitsForEachStubToListen(t *testing.T) {
	root := depsProject(t, false)
	fakeCompose(t, "")
	var waited []string
	trustWaitForStub = func(_ context.Context, name, port string) error {
		waited = append(waited, name+"="+port)
		return nil
	}

	out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items")

	if err != nil || len(waited) != 2 || !strings.HasPrefix(waited[0], "bff=") || !strings.HasPrefix(waited[1], "payments=") || !strings.Contains(out, strings.TrimPrefix(waited[1], "payments=")) {
		t.Fatalf("err = %v, waited %q, output %s", err, waited, out)
	}
}

func TestTrustWaitForStubAcceptsAnyHTTPAnswer(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	previous := trustStubBaseURL
	trustStubBaseURL = func(string) string { return server.URL }
	t.Cleanup(func() { trustStubBaseURL = previous })

	if err := trustWaitForStub(context.Background(), "bff", "0"); err != nil {
		t.Fatalf("err = %v, want a 404 to count as ready", err)
	}
}
