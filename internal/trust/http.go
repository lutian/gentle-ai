package trust

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DriverHTTP sends the requests of a flow file to the feature environment and
// checks each response.
const DriverHTTP = "http"

const httpBodyLogLimit = 4096

type httpFlow struct {
	BaseURL string     `yaml:"base_url"`
	Steps   []httpStep `yaml:"steps"`
}

type httpStep struct {
	Name    string            `yaml:"name"`
	Method  string            `yaml:"method"`
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers,omitempty"`
	JSON    any               `yaml:"json,omitempty"`
	Expect  httpExpect        `yaml:"expect"`
}

type httpExpect struct {
	Status int `yaml:"status"`
	JSON   any `yaml:"json,omitempty"`
}

func loadHTTPFlow(path string) (httpFlow, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return httpFlow{}, err
	}
	var flow httpFlow
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&flow); err != nil && !errors.Is(err, io.EOF) {
		return httpFlow{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if flow.BaseURL == "" {
		return httpFlow{}, fmt.Errorf("%s needs base_url", path)
	}
	if len(flow.Steps) == 0 {
		return httpFlow{}, fmt.Errorf("%s has no steps", path)
	}
	for i, step := range flow.Steps {
		label := step.Name
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		if step.Method == "" {
			return httpFlow{}, fmt.Errorf("%s: step %s needs method", path, label)
		}
		if !strings.HasPrefix(step.Path, "/") {
			return httpFlow{}, fmt.Errorf("%s: step %s path must start with /", path, label)
		}
		if step.Expect.Status == 0 {
			return httpFlow{}, fmt.Errorf("%s: step %s needs expect.status, such as expect: {status: 200}", path, label)
		}
		if step.Name == "" {
			flow.Steps[i].Name = label
		}
	}
	return flow, nil
}

type httpDriver struct{}

func (httpDriver) Run(ctx context.Context, req RunRequest) DriverResult {
	logPath := filepath.Join(req.ArtifactDir, req.Spec.Name+".log")
	var log bytes.Buffer
	result := driveHTTP(ctx, req, &log)
	if err := os.WriteFile(logPath, log.Bytes(), 0o644); err != nil {
		return DriverResult{Detail: fmt.Sprintf("write %s: %v", logPath, err)}
	}
	result.Artifacts = []string{logPath}
	return result
}

func driveHTTP(ctx context.Context, req RunRequest, log *bytes.Buffer) DriverResult {
	flow, err := loadHTTPFlow(filepath.Join(req.Root, filepath.FromSlash(req.Spec.Flow)))
	if err != nil {
		fmt.Fprintln(log, err)
		return DriverResult{Detail: err.Error()}
	}
	expand := func(s string) string {
		return os.Expand(s, func(key string) string {
			if value, ok := req.Env[key]; ok {
				return value
			}
			return os.Getenv(key)
		})
	}
	base := strings.TrimRight(expand(flow.BaseURL), "/")
	client := &http.Client{}
	for _, step := range flow.Steps {
		status, body, err := sendHTTPStep(ctx, client, base, step, expand)
		line := fmt.Sprintf("%s: %s %s -> %d", step.Name, step.Method, step.Path, status)
		if err != nil {
			fmt.Fprintf(log, "FAIL %s: %s %s: %v\n", step.Name, step.Method, step.Path, err)
			return DriverResult{Detail: fmt.Sprintf("step %q: request failed: %v", step.Name, err)}
		}
		mismatch := checkHTTPStep(step.Expect, status, body)
		verdict := "PASS"
		if mismatch != "" {
			verdict = "FAIL"
		}
		fmt.Fprintf(log, "%s %s\n%s\n", verdict, line, truncateBody(body))
		if mismatch != "" {
			return DriverResult{Detail: fmt.Sprintf("step %q: %s", step.Name, mismatch)}
		}
	}
	return DriverResult{Passed: true}
}

func sendHTTPStep(ctx context.Context, client *http.Client, base string, step httpStep, expand func(string) string) (int, []byte, error) {
	var body io.Reader
	if step.JSON != nil {
		encoded, err := json.Marshal(expandJSON(step.JSON, expand))
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, strings.ToUpper(step.Method), base+expand(step.Path), body)
	if err != nil {
		return 0, nil, err
	}
	if step.JSON != nil {
		request.Header.Set("content-type", "application/json")
	}
	for key, value := range step.Headers {
		request.Header.Set(key, expand(value))
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, content, err
}

func expandJSON(value any, expand func(string) string) any {
	switch v := value.(type) {
	case string:
		return expand(v)
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = expandJSON(item, expand)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = expandJSON(item, expand)
		}
		return out
	}
	return value
}

func checkHTTPStep(expect httpExpect, status int, body []byte) string {
	if expect.Status != 0 && status != expect.Status {
		return fmt.Sprintf("status %d, want %d", status, expect.Status)
	}
	if expect.JSON == nil {
		return ""
	}
	var actual any
	if err := json.Unmarshal(body, &actual); err != nil {
		return fmt.Sprintf("response is not JSON: %v", err)
	}
	var want any
	encoded, _ := json.Marshal(expect.JSON)
	_ = json.Unmarshal(encoded, &want)
	return jsonSubset("", want, actual)
}

// jsonSubset reports the first place where actual does not contain want:
// objects may hold extra fields, arrays must match element by element.
func jsonSubset(at string, want, actual any) string {
	field := at
	if field == "" {
		field = "(root)"
	}
	switch w := want.(type) {
	case map[string]any:
		a, ok := actual.(map[string]any)
		if !ok {
			return fmt.Sprintf("json field %s = %s, want an object", field, compactJSON(actual))
		}
		keys := make([]string, 0, len(w))
		for key := range w {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			next := key
			if at != "" {
				next = at + "." + key
			}
			value, found := a[key]
			if !found {
				return fmt.Sprintf("json field %s is missing", next)
			}
			if mismatch := jsonSubset(next, w[key], value); mismatch != "" {
				return mismatch
			}
		}
		return ""
	case []any:
		a, ok := actual.([]any)
		if !ok || len(a) != len(w) {
			return fmt.Sprintf("json field %s = %s, want %s", field, compactJSON(actual), compactJSON(want))
		}
		for i := range w {
			if mismatch := jsonSubset(fmt.Sprintf("%s[%d]", at, i), w[i], a[i]); mismatch != "" {
				return mismatch
			}
		}
		return ""
	}
	if !reflect.DeepEqual(want, actual) {
		return fmt.Sprintf("json field %s = %s, want %s", field, compactJSON(actual), compactJSON(want))
	}
	return ""
}

func compactJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(encoded)
}

func truncateBody(body []byte) string {
	text := strings.TrimSpace(string(body))
	if len(text) > httpBodyLogLimit {
		return text[:httpBodyLogLimit] + "... (truncated)"
	}
	return text
}
