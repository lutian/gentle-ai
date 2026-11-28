package trust

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

// RuleStubContractDrift blocks a recorded stub response that its OpenAPI
// contract does not allow, so a stub cannot drift from the real service.
const RuleStubContractDrift = "stub-contract-drift"

var contractMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

type stubContract struct {
	rel      string
	draft    *jsonschema.Draft
	paths    map[string]any
	comps    any
	compiled map[string]*jsonschema.Schema
}

type stubMapping struct {
	Request struct {
		Method         string `json:"method"`
		URL            string `json:"url"`
		URLPath        string `json:"urlPath"`
		URLPattern     string `json:"urlPattern"`
		URLPathPattern string `json:"urlPathPattern"`
	} `json:"request"`
	Response struct {
		Status       int             `json:"status"`
		JSONBody     json.RawMessage `json:"jsonBody"`
		Body         *string         `json:"body"`
		BodyFileName string          `json:"bodyFileName"`
		Fault        string          `json:"fault"`
	} `json:"response"`
}

// CheckStubContracts checks every recorded response of a dependency that
// names both recordings and an OpenAPI contract: the route, method and
// status must be in the contract, and a JSON body must match its schema.
func CheckStubContracts(root string, cfg Config) ([]Violation, error) {
	var violations []Violation
	for _, d := range cfg.Environment.Dependencies {
		if d.Recordings == "" || d.OpenAPI == "" {
			continue
		}
		contract, err := loadStubContract(root, d.OpenAPI)
		if err != nil {
			violations = append(violations, Violation{Path: d.OpenAPI, Line: 1, Rule: RuleStubContractDrift,
				Message: fmt.Sprintf("the contract of dependency %s cannot be read: %v", d.Name, err)})
			continue
		}
		recordings := filepath.Join(root, filepath.FromSlash(path.Clean(d.Recordings)))
		if _, err := os.Stat(filepath.Join(recordings, "mappings")); err != nil {
			violations = append(violations, Violation{Path: d.Recordings, Line: 1, Rule: RuleStubContractDrift,
				Message: fmt.Sprintf("dependency %s has no mappings folder in %s to check against %s", d.Name, d.Recordings, d.OpenAPI)})
			continue
		}
		var files []string
		err = filepath.WalkDir(recordings, func(p string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(recordings, p)
			if !entry.IsDir() && strings.EqualFold(filepath.Ext(p), ".json") && isMappingFile(filepath.ToSlash(rel)) {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("read the recordings of dependency %s: %w", d.Name, err)
		}
		sort.Strings(files)
		for _, file := range files {
			rel, _ := filepath.Rel(root, file)
			rel = filepath.ToSlash(rel)
			for _, message := range contract.check(root, d.Recordings, file) {
				violations = append(violations, Violation{Path: rel, Line: 1, Rule: RuleStubContractDrift, Message: message})
			}
		}
	}
	return violations, nil
}

// ParseWireMockMappings splits a WireMock mappings file, which holds one
// mapping or a list under "mappings", into its mappings.
func ParseWireMockMappings(content []byte) ([]json.RawMessage, error) {
	var many struct {
		Mappings []json.RawMessage `json:"mappings"`
	}
	if err := json.Unmarshal(content, &many); err != nil {
		return nil, err
	}
	if many.Mappings != nil {
		return many.Mappings, nil
	}
	return []json.RawMessage{json.RawMessage(content)}, nil
}

// isMappingFile reports whether a path inside a recordings folder holds
// mappings: the default ones or those of a scenario.
func isMappingFile(rel string) bool {
	if strings.HasPrefix(rel, "mappings/") {
		return true
	}
	parts := strings.SplitN(rel, "/", 4)
	return len(parts) == 4 && parts[0] == "scenarios" && parts[2] == "mappings"
}

func loadStubContract(root, rel string) (*stubContract, error) {
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path.Clean(rel))))
	if err != nil {
		return nil, err
	}
	var raw any
	if err := yaml.Unmarshal(content, &raw); err != nil {
		return nil, err
	}
	doc, ok := normalizeContract(raw, false).(map[string]any)
	if !ok {
		return nil, errors.New("it is not an OpenAPI document")
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		return nil, errors.New("it has no paths")
	}
	c := &stubContract{rel: rel, draft: jsonschema.Draft4, compiled: map[string]*jsonschema.Schema{}}
	if version := fmt.Sprint(doc["openapi"]); strings.HasPrefix(version, "3.1") {
		c.draft = jsonschema.Draft2020
	} else {
		doc = normalizeContract(doc, true).(map[string]any)
		paths = doc["paths"].(map[string]any)
	}
	c.paths, c.comps = paths, doc["components"]
	return c, nil
}

// normalizeContract turns YAML values into JSON ones; with nullable it also
// rewrites OpenAPI 3.0 `nullable: true` into a JSON Schema null type.
func normalizeContract(v any, nullable bool) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range t {
			out[k] = normalizeContract(val, nullable)
		}
		if nullable && out["nullable"] == true {
			if typ, ok := out["type"].(string); ok {
				out["type"] = []any{typ, "null"}
			}
		}
		return out
	case map[any]any:
		out := map[string]any{}
		for k, val := range t {
			out[fmt.Sprint(k)] = normalizeContract(val, nullable)
		}
		return normalizeContract(out, nullable)
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalizeContract(val, nullable)
		}
		return out
	default:
		return v
	}
}

func (c *stubContract) check(root, recordings, file string) []string {
	content, err := os.ReadFile(file)
	if err != nil {
		return []string{fmt.Sprintf("cannot be read: %v", err)}
	}
	raws, err := ParseWireMockMappings(content)
	if err != nil {
		return []string{fmt.Sprintf("is not a WireMock mapping: %v", err)}
	}
	var messages []string
	for _, raw := range raws {
		var m stubMapping
		if err := json.Unmarshal(raw, &m); err != nil {
			messages = append(messages, fmt.Sprintf("is not a WireMock mapping: %v", err))
			continue
		}
		if message := c.checkMapping(root, recordings, m); message != "" {
			messages = append(messages, message)
		}
	}
	return messages
}

func (c *stubContract) checkMapping(root, recordings string, m stubMapping) string {
	req := m.Request
	if req.URLPattern != "" || req.URLPathPattern != "" {
		return "uses urlPattern, which the contract check cannot match to a path; record it with url or urlPath"
	}
	route := req.URLPath
	if route == "" {
		route, _, _ = strings.Cut(req.URL, "?")
	}
	if route == "" {
		return "is not a WireMock mapping: the request has no url or urlPath"
	}
	method := strings.ToUpper(req.Method)
	template, item := c.matchPath(route)
	if item == nil {
		return fmt.Sprintf("%s %s is not in %s", method, route, c.rel)
	}
	op, ok := item[strings.ToLower(method)].(map[string]any)
	if !ok {
		var has []string
		for _, name := range contractMethods {
			if _, ok := item[name]; ok {
				has = append(has, strings.ToUpper(name))
			}
		}
		return fmt.Sprintf("%s %s is not in %s (the path has %s)", method, route, c.rel, strings.Join(has, ", "))
	}
	if m.Response.Fault != "" {
		return ""
	}
	status := m.Response.Status
	if status == 0 {
		status = 200
	}
	where := fmt.Sprintf("%s %s -> %d", method, route, status)
	operation := method + " " + template
	responses, _ := op["responses"].(map[string]any)
	code := strconv.Itoa(status)
	response, ok := responses[code].(map[string]any)
	if !ok {
		response, ok = responses[code[:1]+"XX"].(map[string]any)
	}
	if !ok {
		response, ok = responses["default"].(map[string]any)
	}
	if !ok {
		var documented []string
		for key := range responses {
			documented = append(documented, key)
		}
		sort.Strings(documented)
		return fmt.Sprintf("%s: status %d is not documented for %s (documented: %s)", where, status, operation, strings.Join(documented, ", "))
	}
	content, _ := response["content"].(map[string]any)
	var schema any
	found := false
	for media, value := range content {
		base, _, _ := strings.Cut(media, ";")
		if base == "application/json" || strings.HasSuffix(base, "+json") {
			found = true
			if v, ok := value.(map[string]any); ok {
				schema = v["schema"]
			}
		}
	}
	if !found {
		return ""
	}
	body, present, err := stubBody(root, recordings, m)
	if err != nil {
		return fmt.Sprintf("%s: %v", where, err)
	}
	if !present {
		return fmt.Sprintf("%s: the response has no body, but the contract documents application/json for %s", where, operation)
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fmt.Sprintf("%s: the body is not JSON, but the contract documents application/json", where)
	}
	if schema == nil {
		return ""
	}
	compiled, err := c.schema(operation+" "+code, schema)
	if err != nil {
		return fmt.Sprintf("%s: the contract schema for %s cannot be used: %v", where, operation, err)
	}
	if err := compiled.Validate(value); err != nil {
		var invalid *jsonschema.ValidationError
		if errors.As(err, &invalid) {
			return fmt.Sprintf("%s: the body does not match the contract schema for %s: %s", where, operation, schemaProblems(invalid))
		}
		return fmt.Sprintf("%s: the body does not match the contract schema for %s: %v", where, operation, err)
	}
	return ""
}

// matchPath finds the contract path a concrete route belongs to, preferring
// the template with the most literal segments.
func (c *stubContract) matchPath(route string) (string, map[string]any) {
	segments := strings.Split(strings.Trim(route, "/"), "/")
	best, bestLiterals := "", -1
	for template := range c.paths {
		parts := strings.Split(strings.Trim(template, "/"), "/")
		if len(parts) != len(segments) {
			continue
		}
		literals := 0
		matched := true
		for i, part := range parts {
			if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
				if segments[i] == "" {
					matched = false
				}
				continue
			}
			if part != segments[i] {
				matched = false
				break
			}
			literals++
		}
		if matched && (literals > bestLiterals || (literals == bestLiterals && template < best)) {
			best, bestLiterals = template, literals
		}
	}
	if bestLiterals < 0 {
		return "", nil
	}
	item, _ := c.paths[best].(map[string]any)
	return best, item
}

func (c *stubContract) schema(key string, schema any) (*jsonschema.Schema, error) {
	if compiled, ok := c.compiled[key]; ok {
		return compiled, nil
	}
	encoded, err := json.Marshal(map[string]any{"components": c.comps, "schema": schema})
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(c.draft)
	const url = "mem://gentle-trust/contract.json"
	if err := compiler.AddResource(url, doc); err != nil {
		return nil, err
	}
	compiled, err := compiler.Compile(url + "#/schema")
	if err != nil {
		return nil, err
	}
	c.compiled[key] = compiled
	return compiled, nil
}

func stubBody(root, recordings string, m stubMapping) ([]byte, bool, error) {
	r := m.Response
	switch {
	case len(r.JSONBody) > 0 && string(r.JSONBody) != "null":
		return r.JSONBody, true, nil
	case r.Body != nil:
		return []byte(*r.Body), true, nil
	case r.BodyFileName != "":
		if !isProjectRelative(r.BodyFileName) {
			return nil, false, fmt.Errorf("bodyFileName %s must stay inside __files", r.BodyFileName)
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path.Clean(recordings)), "__files", filepath.FromSlash(path.Clean(r.BodyFileName))))
		if err != nil {
			return nil, false, fmt.Errorf("bodyFileName %s cannot be read from __files: %v", r.BodyFileName, err)
		}
		return content, true, nil
	}
	return nil, false, nil
}

func schemaProblems(err *jsonschema.ValidationError) string {
	var problems []string
	var leaves func(unit jsonschema.OutputUnit)
	leaves = func(unit jsonschema.OutputUnit) {
		if len(unit.Errors) > 0 {
			for _, child := range unit.Errors {
				leaves(child)
			}
			return
		}
		if unit.Error == nil {
			return
		}
		text := unit.Error.String()
		if unit.InstanceLocation != "" {
			text = "at " + unit.InstanceLocation + ": " + text
		}
		problems = append(problems, text)
	}
	leaves(*err.DetailedOutput())
	if len(problems) == 0 {
		return err.Error()
	}
	return strings.Join(problems, "; ")
}
