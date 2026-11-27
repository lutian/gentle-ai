package trust

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// itemsServer mimics the API fixture; offByOne plants its bug.
func itemsServer(t *testing.T, offByOne bool) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	var items []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("content-type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/items":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			item := map[string]any{"id": len(items) + 1, "name": in["name"]}
			items = append(items, item)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(item)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/items/"):
			var id int
			for _, c := range strings.TrimPrefix(r.URL.Path, "/items/") {
				id = id*10 + int(c-'0')
			}
			if id < 1 || id > len(items) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"detail":"item not found"}`))
				return
			}
			index := id - 1
			if offByOne {
				index = id % len(items)
			}
			_ = json.NewEncoder(w).Encode(items[index])
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

const itemsFlow = `base_url: http://127.0.0.1:${TRUST_API_PORT}
steps:
  - name: create a
    method: POST
    path: /items
    json: {name: a}
    expect: {status: 201}
  - name: create b
    method: POST
    path: /items
    json: {name: b}
    expect: {status: 201}
  - name: get item 1
    method: GET
    path: /items/1
    expect:
      status: 200
      json: {id: 1, name: a}
`

func httpProject(t *testing.T, flow string) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "api", ".trust", "items.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(flow), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func runHTTPDriver(t *testing.T, root string, server *httptest.Server) DriverResult {
	t.Helper()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	spec := DriverSpec{Name: "items", Kind: DriverHTTP, Flow: "api/.trust/items.yaml"}
	return RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Env: map[string]string{"TRUST_API_PORT": u.Port()}, Spec: spec})
}

func TestHTTPDriverPassesWhenEveryStepMatches(t *testing.T) {
	root := httpProject(t, itemsFlow)

	result := runHTTPDriver(t, root, itemsServer(t, false))

	if !result.Passed {
		t.Fatalf("result = %#v, want pass", result)
	}
	log, err := os.ReadFile(filepath.Join(root, "out", "items.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PASS create a: POST /items -> 201", "PASS get item 1: GET /items/1 -> 200", `{"id":1,"name":"a"}`} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("log = %s, want %q", log, want)
		}
	}
}

func TestHTTPDriverFailsOnTheFirstMismatchAndNamesIt(t *testing.T) {
	root := httpProject(t, itemsFlow)

	result := runHTTPDriver(t, root, itemsServer(t, true))

	want := `step "get item 1": json field id = 2, want 1`
	if result.Passed || result.Detail != want {
		t.Fatalf("result = %#v, want detail %q", result, want)
	}
	log, _ := os.ReadFile(filepath.Join(root, "out", "items.log"))
	if !strings.Contains(string(log), `FAIL get item 1: GET /items/1 -> 200`) || !strings.Contains(string(log), `{"id":2,"name":"b"}`) {
		t.Fatalf("log = %s, want the failing response recorded", log)
	}
}

func TestHTTPDriverChecksTheStatus(t *testing.T) {
	root := httpProject(t, "base_url: http://127.0.0.1:${TRUST_API_PORT}\nsteps:\n  - name: missing\n    method: GET\n    path: /items/9\n    expect: {status: 200}\n")

	result := runHTTPDriver(t, root, itemsServer(t, false))

	if result.Passed || result.Detail != `step "missing": status 404, want 200` {
		t.Fatalf("result = %#v", result)
	}
}

func TestHTTPDriverMatchesNestedJSONAsASubset(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"user":{"id":7,"roles":["admin","dev"],"extra":true},"total":1}`))
	}))
	t.Cleanup(server.Close)
	root := httpProject(t, "base_url: http://127.0.0.1:${TRUST_API_PORT}\nsteps:\n  - name: me\n    method: GET\n    path: /me\n    expect:\n      status: 200\n      json: {user: {id: 7, roles: [admin, dev]}}\n")

	if result := runHTTPDriver(t, root, server); !result.Passed {
		t.Fatalf("result = %#v, want a subset match", result)
	}
}

func TestHTTPDriverRejectsAnInvalidFlow(t *testing.T) {
	for flow, want := range map[string]string{
		"steps: []\n":                     "base_url",
		"base_url: http://x\nsteps: []\n": "no steps",
		"base_url: http://x\nsteps:\n  - name: a\n    path: /a\n":                  "needs method",
		"base_url: http://x\nsteps:\n  - name: a\n    method: GET\n    path: a\n":  "must start with /",
		"base_url: http://x\nsteps:\n  - name: a\n    method: GET\n    path: /a\n": "step a needs expect.status",
		"base_url: http://x\nunknown: 1\n":                                         "unknown",
	} {
		root := httpProject(t, flow)
		result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: DriverSpec{Name: "items", Kind: DriverHTTP, Flow: "api/.trust/items.yaml"}})
		if result.Passed || !strings.Contains(result.Detail, want) {
			t.Fatalf("flow %q: result = %#v, want %q", flow, result, want)
		}
	}
}

func TestParseConfigValidatesHTTPAndPlaywrightDrivers(t *testing.T) {
	ok := "version: 1\nenabled: true\ndrivers:\n  - name: api\n    kind: http\n    flow: api/.trust/items.yaml\n  - name: web\n    kind: playwright\n    app: web\n    flow: web/e2e/add-name.spec.ts\n"
	if _, err := ParseConfig([]byte(ok)); err != nil {
		t.Fatalf("ParseConfig error = %v", err)
	}
	atRoot := "version: 1\nenabled: true\ndrivers:\n  - name: web\n    kind: playwright\n    app: .\n    flow: e2e/add-name.spec.ts\n"
	if _, err := ParseConfig([]byte(atRoot)); err != nil {
		t.Fatalf("ParseConfig with the app at the project root error = %v", err)
	}
	for body, want := range map[string]string{
		"drivers:\n  - name: a\n    kind: http\n":                                     "needs flow",
		"drivers:\n  - name: a\n    kind: http\n    flow: f.yaml\n    app: api\n":     "http drivers do not use app",
		"drivers:\n  - name: a\n    kind: playwright\n    flow: e2e/a.spec.ts\n":      "needs app",
		"drivers:\n  - name: a\n    kind: playwright\n    app: web\n":                 "needs flow",
		"drivers:\n  - name: a\n    kind: playwright\n    app: ../web\n    flow: a\n": "project-relative",
	} {
		if _, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("ParseConfig(%q) error = %v, want %q", body, err, want)
		}
	}
}
