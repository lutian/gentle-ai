package trust

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const payContract = `openapi: 3.0.3
info: {title: Payments, version: "1.0"}
paths:
  /pay/{id}:
    get:
      parameters: [{name: id, in: path, required: true, schema: {type: integer}}]
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: object
                required: [status]
                properties:
                  status: {type: string, enum: [paid, refused]}
                  amount: {$ref: "#/components/schemas/Amount"}
        "404":
          description: not found
components:
  schemas:
    Amount: {type: integer, minimum: 0}
`

func stubProject(t *testing.T, mappings map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"contracts/pay.yaml":                     payContract,
		"stubs/pay/__files/pay2.json":            `{"status": "paid"}`,
		".gentle-ai/trust.yaml":                  "",
		"stubs/pay/mappings/.keep":               "",
		"stubs/unchecked/mappings/anything.json": `{"request": {"method": "GET", "url": "/x"}, "response": {"status": 999}}`,
	}
	for name, body := range mappings {
		files["stubs/pay/mappings/"+name] = body
	}
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func stubConfig() Config {
	return Config{Version: 1, Enabled: true, Environment: Environment{Dependencies: []Dependency{
		{Name: "pay", Port: "P", OpenAPI: "contracts/pay.yaml", Recordings: "stubs/pay"},
		{Name: "unchecked", Port: "Q", Recordings: "stubs/unchecked"},
		{Name: "bff", Port: "R", OpenAPI: "contracts/pay.yaml"},
	}}}
}

func checkStubs(t *testing.T, mappings map[string]string) map[string]string {
	t.Helper()
	root := stubProject(t, mappings)
	violations, err := CheckStubContracts(root, stubConfig())
	if err != nil {
		t.Fatalf("CheckStubContracts error = %v", err)
	}
	got := map[string]string{}
	for _, v := range violations {
		if v.Rule != RuleStubContractDrift {
			t.Fatalf("violation %#v has rule %s", v, v.Rule)
		}
		got[v.Path] += v.Message
	}
	return got
}

func TestCheckStubContractsAcceptsRecordingsTheContractAllows(t *testing.T) {
	got := checkStubs(t, map[string]string{
		"json-body.json": `{"request": {"method": "GET", "url": "/pay/1?trace=1"}, "response": {"status": 200, "jsonBody": {"status": "paid", "amount": 5}}}`,
		"body-file.json": `{"request": {"method": "GET", "urlPath": "/pay/2"}, "response": {"status": 200, "bodyFileName": "pay2.json"}}`,
		"body-text.json": `{"request": {"method": "GET", "url": "/pay/3"}, "response": {"status": 200, "body": "{\"status\": \"refused\"}"}}`,
		"not-found.json": `{"request": {"method": "GET", "url": "/pay/9"}, "response": {"status": 404}}`,
		"several.json":   `{"mappings": [{"request": {"method": "GET", "url": "/pay/4"}, "response": {"status": 200, "jsonBody": {"status": "paid"}}}]}`,
	})
	if len(got) != 0 {
		t.Fatalf("violations = %v, want none", got)
	}
}

func TestCheckStubContractsBlocksRecordingsThatDriftFromTheContract(t *testing.T) {
	got := checkStubs(t, map[string]string{
		"enum.json":     `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200, "jsonBody": {"status": "pending"}}}`,
		"ref.json":      `{"request": {"method": "GET", "url": "/pay/2"}, "response": {"status": 200, "jsonBody": {"status": "paid", "amount": -1}}}`,
		"missing.json":  `{"request": {"method": "GET", "url": "/pay/3"}, "response": {"status": 200, "jsonBody": {"amount": 1}}}`,
		"route.json":    `{"request": {"method": "GET", "url": "/refund/1"}, "response": {"status": 200}}`,
		"method.json":   `{"request": {"method": "POST", "url": "/pay/1"}, "response": {"status": 200}}`,
		"status.json":   `{"request": {"method": "GET", "url": "/pay/4"}, "response": {"status": 500}}`,
		"pattern.json":  `{"request": {"method": "GET", "urlPattern": "/pay/.*"}, "response": {"status": 200}}`,
		"not-json.json": `{"request": {"method": "GET", "url": "/pay/5"}, "response": {"status": 200, "body": "<html>"}}`,
		"broken.json":   `{"request": `,
	})
	want := map[string]string{
		"enum.json":     "GET /pay/1 -> 200: the body does not match the contract schema for GET /pay/{id}: at /status:",
		"ref.json":      "GET /pay/2 -> 200: the body does not match the contract schema for GET /pay/{id}: at /amount:",
		"missing.json":  "GET /pay/3 -> 200: the body does not match the contract schema for GET /pay/{id}: missing property 'status'",
		"route.json":    "GET /refund/1 is not in contracts/pay.yaml",
		"method.json":   "POST /pay/1 is not in contracts/pay.yaml (the path has GET)",
		"status.json":   "GET /pay/4 -> 500: status 500 is not documented for GET /pay/{id} (documented: 200, 404)",
		"pattern.json":  "uses urlPattern, which the contract check cannot match to a path; record it with url or urlPath",
		"not-json.json": "GET /pay/5 -> 200: the body is not JSON, but the contract documents application/json",
		"broken.json":   "is not a WireMock mapping:",
	}
	var names []string
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path := "stubs/pay/mappings/" + name
		if !strings.Contains(got[path], want[name]) {
			t.Fatalf("%s: violation %q, want it to contain %q\nall: %v", name, got[path], want[name], got)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("violations on %d files, want %d: %v", len(got), len(want), got)
	}
}

func TestCheckStubContractsBlocksAnUnreadableContract(t *testing.T) {
	root := stubProject(t, map[string]string{"ok.json": `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200}}`})
	if err := os.WriteFile(filepath.Join(root, "contracts", "pay.yaml"), []byte("paths: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	violations, err := CheckStubContracts(root, stubConfig())

	if err != nil || len(violations) != 1 || violations[0].Path != "contracts/pay.yaml" || !strings.Contains(violations[0].Message, "the contract of dependency pay cannot be read") {
		t.Fatalf("violations = %#v, err = %v", violations, err)
	}
}

func TestCheckStubContractsHonorsNullableFromOpenAPI30(t *testing.T) {
	root := stubProject(t, map[string]string{
		"null.json": `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200, "jsonBody": {"status": "paid", "note": null}}}`,
		"text.json": `{"request": {"method": "GET", "url": "/pay/2"}, "response": {"status": 200, "jsonBody": {"status": "paid", "note": 3}}}`,
	})
	contract := strings.Replace(payContract, "amount: {$ref:", "note: {type: string, nullable: true}\n                  amount: {$ref:", 1)
	if err := os.WriteFile(filepath.Join(root, "contracts", "pay.yaml"), []byte(contract), 0o644); err != nil {
		t.Fatal(err)
	}

	violations, err := CheckStubContracts(root, stubConfig())

	if err != nil || len(violations) != 1 || violations[0].Path != "stubs/pay/mappings/text.json" || !strings.Contains(violations[0].Message, "at /note:") {
		t.Fatalf("violations = %#v, err = %v", violations, err)
	}
}

func TestCheckStubContractsCoversOpenAPI31RangesDefaultAndProblemJSON(t *testing.T) {
	root := stubProject(t, map[string]string{
		"null.json":     `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 201, "jsonBody": {"status": null}}}`,
		"wrong.json":    `{"request": {"method": "GET", "url": "/pay/2"}, "response": {"status": 201, "jsonBody": {"status": 3}}}`,
		"problem.json":  `{"request": {"method": "GET", "url": "/pay/3"}, "response": {"status": 503, "jsonBody": {"title": 7}}}`,
		"problem2.json": `{"request": {"method": "GET", "url": "/pay/4"}, "response": {"status": 503, "jsonBody": {"title": "down"}}}`,
		"const.json":    `{"request": {"method": "GET", "url": "/pay/5"}, "response": {"status": 200, "jsonBody": {"kind": "cash"}}}`,
	})
	contract := `openapi: 3.1
paths:
  /pay/{id}:
    get:
      responses:
        "2XX":
          description: ok
          content:
            application/json:
              schema: {type: object, properties: {status: {type: [string, "null"]}, kind: {const: card}}}
        default:
          description: error
          content:
            application/problem+json:
              schema: {type: object, properties: {title: {type: string}}}
`
	if err := os.WriteFile(filepath.Join(root, "contracts", "pay.yaml"), []byte(contract), 0o644); err != nil {
		t.Fatal(err)
	}

	violations, err := CheckStubContracts(root, stubConfig())

	got := map[string]string{}
	for _, v := range violations {
		got[v.Path] = v.Message
	}
	if err != nil || len(got) != 3 || !strings.Contains(got["stubs/pay/mappings/const.json"], "at /kind:") || !strings.Contains(got["stubs/pay/mappings/wrong.json"], "at /status:") || !strings.Contains(got["stubs/pay/mappings/problem.json"], "at /title:") {
		t.Fatalf("violations = %v, err = %v", got, err)
	}
}
