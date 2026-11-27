package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type adminCall struct{ method, path, body string }

func fakeWireMockAdmin(t *testing.T, failImport bool) *[]adminCall {
	t.Helper()
	var mu sync.Mutex
	calls := &[]adminCall{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		*calls = append(*calls, adminCall{r.Method, r.URL.Path, string(body)})
		mu.Unlock()
		if failImport && r.URL.Path == "/__admin/mappings" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"errors":[{"title":"bad mapping"}]}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	previous := trustStubBaseURL
	trustStubBaseURL = func(string) string { return server.URL }
	t.Cleanup(func() { trustStubBaseURL = previous })
	return calls
}

func scenarioProject(t *testing.T) string {
	t.Helper()
	root := newTrustGitRoot(t)
	enableTrust(t, root, "version: 1\nenabled: true\nenvironment:\n  dependencies:\n    - name: payments\n      port: TRUST_PAY_PORT\n      recordings: stubs/payments\n"+
		"drivers:\n  - name: happy\n    kind: command\n    run: [true]\n  - name: refused\n    kind: command\n    run: [true]\n    scenarios: {payments: refused}\n")
	writeProjectFile(t, root, "stubs/payments/mappings/pay.json", `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200}}`)
	writeProjectFile(t, root, "stubs/payments/scenarios/refused/mappings/refused.json", `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 402}}`)
	writeProjectFile(t, root, "stubs/payments/scenarios/refused/mappings/more.json", `{"mappings": [{"request": {"method": "GET", "url": "/pay/2"}, "response": {"status": 402}}]}`)
	fakeCompose(t, "")
	if out, err := runTrustCapture("env", "up", "--cwd", root, "--feature", "items"); err != nil {
		t.Fatalf("env up: err = %v, output %s", err, out)
	}
	return root
}

func TestRunTrustRunLoadsEachDriversScenarioOnTopOfTheDefaults(t *testing.T) {
	root := scenarioProject(t)
	calls := fakeWireMockAdmin(t, false)

	out, err := runTrustCapture("run", "--cwd", root, "--feature", "items", "--json")
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	var got []string
	for _, c := range *calls {
		got = append(got, c.method+" "+c.path)
	}
	want := "POST /__admin/mappings/reset,POST /__admin/mappings/reset,POST /__admin/mappings,POST /__admin/mappings,POST /__admin/mappings/reset"
	if strings.Join(got, ",") != want {
		t.Fatalf("admin calls = %q, want %q", got, want)
	}
	if !strings.Contains((*calls)[2].body+(*calls)[3].body, `"url": "/pay/2"`) || !strings.Contains((*calls)[2].body+(*calls)[3].body, `"status": 402`) {
		t.Fatalf("scenario mappings sent = %q %q", (*calls)[2].body, (*calls)[3].body)
	}
	var report trustRunReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("report: %v\n%s", err, out)
	}
	if report.Results[0].Scenarios != nil || report.Results[1].Scenarios["payments"] != "refused" {
		t.Fatalf("scenarios in report = %v, %v", report.Results[0].Scenarios, report.Results[1].Scenarios)
	}
}

func TestRunTrustRunFailsADriverWhoseScenarioCannotLoad(t *testing.T) {
	root := scenarioProject(t)
	fakeWireMockAdmin(t, true)

	out, err := runTrustCapture("run", "--cwd", root, "--feature", "items")

	if err == nil || !strings.Contains(out, "PASS happy") || !strings.Contains(out, "FAIL refused (command): scenario refused of payments did not load: POST /__admin/mappings answered 422") {
		t.Fatalf("err = %v, output %s", err, out)
	}

	writeProjectFile(t, root, ".gentle-ai/trust.yaml", strings.Replace(readFile(t, root, ".gentle-ai/trust.yaml"), "refused}", "gone}", 1))
	fakeWireMockAdmin(t, false)
	out, _ = runTrustCapture("run", "--cwd", root, "--feature", "items")
	if !strings.Contains(out, "FAIL refused (command): scenario gone of payments has no folder stubs/payments/scenarios/gone/mappings") {
		t.Fatalf("missing scenario output %s", out)
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
