package trust

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Built-in guardrail rule identifiers.
const (
	RuleNoCodeComments        = "no-code-comments"
	RuleFeatureIsolation      = "feature-isolation"
	RuleReactNoUseEffect      = "react-no-use-effect"
	RuleComposeNoSideEffects  = "compose-no-side-effects"
	RuleFastAPIRouterNoDBCall = "fastapi-router-no-db"
)

// BuiltinRules lists every rule of the global opinionated base.
var BuiltinRules = []string{
	RuleNoCodeComments,
	RuleFeatureIsolation,
	RuleReactNoUseEffect,
	RuleComposeNoSideEffects,
	RuleFastAPIRouterNoDBCall,
}

const maxCheckedFileBytes = 1 << 20

// Guardrails is the per-project override of the global base: rules to turn
// off, the folders whose children are features, and extra regex rules.
type Guardrails struct {
	Disable      []string     `yaml:"disable,omitempty"`
	FeatureRoots []string     `yaml:"feature_roots,omitempty"`
	Custom       []CustomRule `yaml:"custom,omitempty"`
}

// CustomRule blocks code lines (comments and string contents excluded)
// matching Pattern in files matching any of Paths (all files when empty).
type CustomRule struct {
	ID      string   `yaml:"id"`
	Pattern string   `yaml:"pattern"`
	Paths   []string `yaml:"paths,omitempty"`
	Message string   `yaml:"message"`
}

// Violation is one blocked line.
type Violation struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// Validate rejects overrides the engine cannot honor.
func (g Guardrails) Validate() error {
	for _, id := range g.Disable {
		if !isBuiltinRule(id) {
			return fmt.Errorf("guardrails.disable: unknown rule %q (known: %s)", id, strings.Join(BuiltinRules, ", "))
		}
	}
	for _, root := range g.FeatureRoots {
		clean := path.Clean(filepath.ToSlash(root))
		if root == "" || path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("guardrails.feature_roots: %q must be a project-relative folder", root)
		}
	}
	seen := map[string]bool{}
	for _, rule := range g.Custom {
		if !strings.HasPrefix(rule.ID, "custom-") || len(rule.ID) == len("custom-") {
			return fmt.Errorf("guardrails.custom: id %q must start with \"custom-\"", rule.ID)
		}
		if seen[rule.ID] {
			return fmt.Errorf("guardrails.custom: duplicate id %q", rule.ID)
		}
		seen[rule.ID] = true
		if _, err := regexp.Compile(rule.Pattern); err != nil || rule.Pattern == "" {
			return fmt.Errorf("guardrails.custom: %s has an invalid pattern %q", rule.ID, rule.Pattern)
		}
		if strings.TrimSpace(rule.Message) == "" {
			return fmt.Errorf("guardrails.custom: %s needs a message", rule.ID)
		}
		for _, glob := range rule.Paths {
			if _, err := globRegexp(glob); err != nil {
				return fmt.Errorf("guardrails.custom: %s has an invalid path glob %q", rule.ID, glob)
			}
		}
	}
	return nil
}

func isBuiltinRule(id string) bool {
	for _, known := range BuiltinRules {
		if id == known {
			return true
		}
	}
	return false
}

// Check runs every enabled rule over the given project-relative files and
// returns violations sorted by path, line, and rule.
func Check(root string, g Guardrails, files []string) ([]Violation, error) {
	if err := g.Validate(); err != nil {
		return nil, err
	}
	disabled := map[string]bool{}
	for _, id := range g.Disable {
		disabled[id] = true
	}
	custom := make([]compiledCustomRule, 0, len(g.Custom))
	for _, rule := range g.Custom {
		compiled, err := compileCustomRule(rule)
		if err != nil {
			return nil, err
		}
		custom = append(custom, compiled)
	}

	var violations []Violation
	for _, rel := range files {
		rel = filepath.ToSlash(rel)
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
		if len(content) > maxCheckedFileBytes || bytes.IndexByte(content, 0) >= 0 {
			continue
		}
		lang := languageForPath(rel)
		src := scanSource(lang, string(content))
		add := func(line int, rule, message string) {
			if !disabled[rule] {
				violations = append(violations, Violation{Path: rel, Line: line, Rule: rule, Message: message})
			}
		}
		if lang != langUnknown {
			checkComments(src, add)
			checkFeatureIsolation(rel, lang, src, g.FeatureRoots, add)
		}
		switch lang {
		case langTypeScript:
			checkCodePattern(src, reactUseEffect, RuleReactNoUseEffect, "useEffect is banned; derive state or move the effect into an event handler or a data hook", add)
		case langKotlin:
			checkCodePattern(src, composeEffect, RuleComposeNoSideEffects, "LaunchedEffect/DisposableEffect are banned in screens; move the effect into the ViewModel", add)
		case langPython:
			checkFastAPIRouter(src, add)
		}
		for _, rule := range custom {
			if rule.matchesPath(rel) {
				checkCodePattern(src, rule.pattern, rule.id, rule.message, add)
			}
		}
	}
	sort.Slice(violations, func(i, j int) bool {
		a, b := violations[i], violations[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Rule < b.Rule
	})
	return violations, nil
}

var allowedCommentPragmas = []string{"eslint-", "@ts-", "prettier-ignore", "noqa", "type:", "pragma:", "pylint:", "ktlint-"}

func checkComments(src scannedSource, add func(int, string, string)) {
	for _, c := range src.comments {
		if c.kind == commentDoc {
			continue
		}
		body := strings.TrimSpace(strings.TrimLeft(c.text, "/#*"))
		if c.line == 1 && strings.HasPrefix(c.text, "#!") {
			continue
		}
		if isPragma(body) {
			continue
		}
		add(c.line, RuleNoCodeComments, "explanatory comments are banned; name the code so it explains itself (doc comments on public API are allowed)")
	}
}

func isPragma(body string) bool {
	for _, pragma := range allowedCommentPragmas {
		if strings.HasPrefix(body, pragma) {
			return true
		}
	}
	return false
}

var (
	reactUseEffect = regexp.MustCompile(`\buseEffect\b`)
	composeEffect  = regexp.MustCompile(`\b(LaunchedEffect|DisposableEffect)\s*\(`)
	fastAPIImport  = regexp.MustCompile(`^\s*(from\s+fastapi\b|import\s+fastapi\b)`)
	sqlAlchemyUse  = regexp.MustCompile(`^\s*(from\s+sqlalchemy\b|import\s+sqlalchemy\b)|\b(session|db)\.(execute|scalars?|add|add_all|commit|delete|flush|query|get|merge|refresh)\s*\(|\bselect\s*\(`)
)

func checkCodePattern(src scannedSource, pattern *regexp.Regexp, rule, message string, add func(int, string, string)) {
	for i, line := range src.code {
		if pattern.MatchString(line) {
			add(i+1, rule, message)
		}
	}
}

func checkFastAPIRouter(src scannedSource, add func(int, string, string)) {
	isRouter := false
	for _, line := range src.code {
		if fastAPIImport.MatchString(line) {
			isRouter = true
			break
		}
	}
	if isRouter {
		checkCodePattern(src, sqlAlchemyUse, RuleFastAPIRouterNoDBCall, "HTTP layer must not touch the database; call an application service or repository instead", add)
	}
}

type compiledCustomRule struct {
	id      string
	message string
	pattern *regexp.Regexp
	paths   []*regexp.Regexp
}

func compileCustomRule(rule CustomRule) (compiledCustomRule, error) {
	compiled := compiledCustomRule{id: rule.ID, message: rule.Message, pattern: regexp.MustCompile(rule.Pattern)}
	for _, glob := range rule.Paths {
		re, err := globRegexp(glob)
		if err != nil {
			return compiledCustomRule{}, err
		}
		compiled.paths = append(compiled.paths, re)
	}
	return compiled, nil
}

func (r compiledCustomRule) matchesPath(rel string) bool {
	if len(r.paths) == 0 {
		return true
	}
	for _, re := range r.paths {
		if re.MatchString(rel) {
			return true
		}
	}
	return false
}

// globRegexp supports *, ?, and ** (any number of directories).
func globRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch {
		case strings.HasPrefix(glob[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i++
		case glob[i] == '*':
			b.WriteString("[^/]*")
		case glob[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

var (
	tsImport     = regexp.MustCompile(`(?:\bfrom|\bimport|\brequire\s*\()\s*["'\x60]([^"'\x60]+)["'\x60]`)
	pyFromImport = regexp.MustCompile(`^\s*from\s+(\.*)([\w.]*)\s+import\b`)
	pyImport     = regexp.MustCompile(`^\s*import\s+([\w.]+(?:\s*,\s*[\w.]+)*)`)
	ktImport     = regexp.MustCompile(`^\s*import\s+([\w.*]+)`)
)

func checkFeatureIsolation(rel string, lang language, src scannedSource, roots []string, add func(int, string, string)) {
	root, feature, ok := owningFeature(rel, roots)
	if !ok {
		return
	}
	report := func(line int, other string) {
		add(line, RuleFeatureIsolation, fmt.Sprintf("feature %q imports private internals of feature %q; import only its public top level", feature, other))
	}
	for i, code := range src.code {
		line := i + 1
		switch lang {
		case langTypeScript:
			for _, m := range tsImport.FindAllStringSubmatchIndex(src.lines[i], -1) {
				if strings.TrimSpace(code[m[0]:m[0]+4]) == "" {
					continue
				}
				spec := src.lines[i][m[2]:m[3]]
				if other, private := tsPrivateImport(rel, root, feature, spec); private {
					report(line, other)
				}
			}
		case langPython:
			for _, module := range pythonModules(rel, code) {
				if other, private := modulePrivate(module, pythonPackagePrefix(root), feature, 1); private {
					report(line, other)
				}
			}
		case langKotlin:
			m := ktImport.FindStringSubmatch(code)
			if m == nil {
				continue
			}
			prefix, ok := kotlinPackagePrefix(root)
			if !ok {
				continue
			}
			if other, private := kotlinPrivateImport(m[1], prefix, feature); private {
				report(line, other)
			}
		}
	}
}

func owningFeature(rel string, roots []string) (root, feature string, ok bool) {
	best := ""
	for _, candidate := range roots {
		clean := path.Clean(filepath.ToSlash(candidate))
		if strings.HasPrefix(rel, clean+"/") && len(clean) > len(best) {
			best = clean
		}
	}
	if best == "" {
		return "", "", false
	}
	rest := strings.TrimPrefix(rel, best+"/")
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return "", "", false
	}
	return best, rest[:slash], true
}

func tsPrivateImport(rel, root, feature, spec string) (string, bool) {
	var target string
	switch {
	case strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../"):
		target = path.Join(path.Dir(rel), spec)
	default:
		marker := path.Base(root) + "/"
		idx := strings.Index(spec, marker)
		if idx < 0 || (idx > 0 && spec[idx-1] != '/') {
			return "", false
		}
		target = root + "/" + spec[idx+len(marker):]
	}
	if !strings.HasPrefix(target, root+"/") {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(target, root+"/"), "/")
	other := parts[0]
	if other == feature || len(parts) == 1 {
		return other, false
	}
	if len(parts) == 2 && strings.TrimSuffix(parts[1], path.Ext(parts[1])) == "index" {
		return other, false
	}
	return other, true
}

func pythonPackagePrefix(root string) string {
	return path.Base(root)
}

func pythonModules(rel, code string) []string {
	if m := pyFromImport.FindStringSubmatch(code); m != nil {
		dots, module := m[1], m[2]
		if dots == "" {
			return []string{module}
		}
		pkg := strings.Split(path.Dir(rel), "/")
		up := len(dots) - 1
		if up > len(pkg) {
			return nil
		}
		base := pkg[:len(pkg)-up]
		resolved := strings.Join(base, ".")
		if module != "" {
			resolved += "." + module
		}
		return []string{resolved}
	}
	if m := pyImport.FindStringSubmatch(code); m != nil {
		var modules []string
		for _, part := range strings.Split(m[1], ",") {
			modules = append(modules, strings.TrimSpace(part))
		}
		return modules
	}
	return nil
}

func modulePrivate(module, prefix, feature string, minPrivateDepth int) (string, bool) {
	idx := strings.Index("."+module+".", "."+prefix+".")
	if idx < 0 {
		return "", false
	}
	rest := strings.TrimPrefix(module[idx:], prefix)
	rest = strings.TrimPrefix(rest, ".")
	if rest == "" {
		return "", false
	}
	parts := strings.Split(rest, ".")
	other := parts[0]
	if other == feature {
		return other, false
	}
	return other, len(parts)-1 >= minPrivateDepth
}

func kotlinPackagePrefix(root string) (string, bool) {
	parts := strings.Split(root, "/")
	for i, part := range parts {
		if (part == "java" || part == "kotlin") && i+1 < len(parts) {
			return strings.Join(parts[i+1:], "."), true
		}
	}
	return "", false
}

func kotlinPrivateImport(imported, prefix, feature string) (string, bool) {
	if !strings.HasPrefix(imported, prefix+".") {
		return "", false
	}
	parts := strings.Split(strings.TrimPrefix(imported, prefix+"."), ".")
	other := parts[0]
	if other == feature || len(parts) < 3 {
		return other, false
	}
	first := []rune(parts[1])
	if len(first) == 0 || parts[1] == "*" {
		return other, false
	}
	return other, unicode.IsLower(first[0])
}
