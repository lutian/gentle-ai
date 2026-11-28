package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const (
	trustEvidenceUsage = "usage: gentle-ai trust evidence --cwd <project-root> --feature <name> --spec <spec-file> [--risk <summary>] [--base-ref <ref>]"
	trustRunTimeLayout = "20060102T150405.000000000Z"
)

type trustEvidenceOptions struct {
	cwd, feature, spec, risk, baseRef string
}

func parseTrustEvidenceOptions(args []string) (trustEvidenceOptions, bool) {
	var opts trustEvidenceOptions
	for i := 0; i < len(args); i++ {
		if i+1 >= len(args) {
			return opts, false
		}
		value := args[i+1]
		switch args[i] {
		case "--cwd":
			opts.cwd = value
		case "--feature":
			opts.feature = value
		case "--spec":
			opts.spec = value
		case "--risk":
			opts.risk = value
		case "--base-ref":
			opts.baseRef = value
		default:
			return opts, false
		}
		i++
	}
	if strings.TrimSpace(opts.cwd) == "" || !trust.ValidFeatureName(opts.feature) || strings.TrimSpace(opts.spec) == "" {
		return opts, false
	}
	return opts, true
}

// trustEvidence is a complete evidence package; Dir holds EVIDENCE.md,
// the PR body.
type trustEvidence struct {
	Dir string
}

func runTrustEvidence(args []string, stdout io.Writer) error {
	opts, ok := parseTrustEvidenceOptions(args[1:])
	if !ok {
		return errors.New(trustEvidenceUsage)
	}
	evidence, err := buildTrustEvidence(opts, stdout)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "evidence: complete, wrote %s\n", filepath.Join(evidence.Dir, "EVIDENCE.md"))
	return nil
}

// buildTrustEvidence checks every mandatory part of the evidence package,
// prints each missing one, and writes the package only when none is missing.
func buildTrustEvidence(opts trustEvidenceOptions, stdout io.Writer) (trustEvidence, error) {
	root, err := trustProjectRoot(opts.cwd)
	if err != nil {
		return trustEvidence{}, err
	}
	rerun := fmt.Sprintf("'gentle-ai trust evidence --cwd %s --feature %s --spec %s'", root, opts.feature, opts.spec)
	runCommand := fmt.Sprintf("'gentle-ai trust run --cwd %s --feature %s'", root, opts.feature)
	if dirty, err := gitOutput(root, "status", "--porcelain"); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: read git status: %w; rerun %s", err, rerun)
	} else if strings.TrimSpace(dirty) != "" {
		return trustEvidence{}, fmt.Errorf("trust evidence: %s has uncommitted changes, so the evidence would not match a commit; commit them, then rerun 'gentle-ai trust run --cwd %s --feature %s' and 'gentle-ai trust evidence --cwd %s --feature %s --spec %s'", root, root, opts.feature, root, opts.feature, opts.spec)
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return trustEvidence{}, err
	}
	if !found || !cfg.Enabled {
		return trustEvidence{}, fmt.Errorf("trust evidence: the trust layer is not enabled in %s; run 'gentle-ai trust init --cwd %s' first", root, root)
	}
	specRel := filepath.ToSlash(filepath.Clean(opts.spec))
	specContent, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(specRel)))
	if err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: read the spec file: %w; pass --spec with a project-relative file and rerun", err)
	}
	featureMap, _, err := trust.LoadFeatureMap(root, cfg)
	if err != nil {
		return trustEvidence{}, err
	}
	unprovenContent, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(trust.UnprovenSpecsRelPath)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return trustEvidence{}, fmt.Errorf("trust evidence: read %s: %w", trust.UnprovenSpecsRelPath, err)
	}
	unproven, err := trust.ParseUnprovenSpecs(unprovenContent)
	if err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: %w; fix it and rerun %s", err, rerun)
	}

	headOut, err := gitOutput(root, "rev-parse", "HEAD")
	if err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: resolve HEAD: %w; commit the change and rerun 'gentle-ai trust evidence --cwd %s --feature %s --spec %s'", err, root, opts.feature, opts.spec)
	}
	head := strings.TrimSpace(headOut)
	var missing []string
	run, runDir, err := latestTrustRun(root, opts.feature)
	if err != nil {
		return trustEvidence{}, err
	}
	var results []trust.DriverResult
	switch {
	case runDir == "":
		missing = append(missing, fmt.Sprintf("a trust run of feature %s; run %s", opts.feature, runCommand))
	case run.Commit == "":
		missing = append(missing, fmt.Sprintf("a trust run of the current commit; the latest run %s records no commit; rerun %s", filepath.Base(runDir), runCommand))
	case run.Dirty:
		missing = append(missing, fmt.Sprintf("a trust run of the current commit; the latest run tested uncommitted changes; commit them (and add the files drivers write to .gitignore) and rerun %s", runCommand))
	case run.Commit != head:
		missing = append(missing, fmt.Sprintf("a trust run of the current commit; the latest run tested %s, not HEAD %s; rerun %s", shortCommit(run.Commit), shortCommit(head), runCommand))
	default:
		results = run.Results
		if !run.Passed {
			var failed []string
			for _, r := range run.Results {
				if !r.Passed {
					failed = append(failed, fmt.Sprintf("%s failed: %s", r.Name, r.Detail))
				}
			}
			if run.Interrupted {
				failed = append(failed, "the run was interrupted")
			}
			missing = append(missing, fmt.Sprintf("a passing trust run; %s; fix the feature and rerun %s", strings.Join(failed, "; "), runCommand))
		}
		for _, r := range run.Results {
			if trust.NeedsRecording(r.Kind) && len(trustRecordings(r)) == 0 {
				missing = append(missing, fmt.Sprintf("driver %s (%s) recorded no video or screenshot; check its artifacts in %s and rerun %s", r.Name, r.Kind, runDir, runCommand))
			}
		}
	}

	ids := trust.SpecIDs(specContent)
	if len(ids) == 0 {
		missing = append(missing, fmt.Sprintf("a spec checklist; %s lists no specs such as '- S1 — ...'; write them and rerun %s", specRel, rerun))
	}
	proofs := trust.ProveSpecs(specRel, ids, featureMap, results, unproven)
	for _, p := range proofs {
		if !p.Covered() {
			missing = append(missing, fmt.Sprintf("%s is not proven: no passing driver is linked to %s#%s in the feature map; link a driver to it or justify it in %s", p.ID, specRel, p.ID, trust.UnprovenSpecsRelPath))
		}
	}

	var check bytes.Buffer
	checkErr := runTrustCheck(root, trustOptions{json: true, baseRef: opts.baseRef, trackedOnly: true}, &check)
	var report trustCheckReport
	if err := json.Unmarshal(check.Bytes(), &report); err != nil {
		if checkErr != nil {
			return trustEvidence{}, checkErr
		}
		return trustEvidence{}, fmt.Errorf("trust evidence: read the trust check report: %w; rerun %s", err, rerun)
	}
	// A failing check with no violations failed for another reason, such as
	// an unusable --base-ref; it is not a clean report.
	if checkErr != nil && len(report.Violations) == 0 {
		return trustEvidence{}, checkErr
	}
	if n := len(report.Violations); n > 0 {
		var listed []string
		for _, v := range report.Violations {
			listed = append(listed, v.Path+" "+v.Rule)
		}
		noun := "violations"
		if n == 1 {
			noun = "violation"
		}
		missing = append(missing, fmt.Sprintf("a clean guardrail report; trust check reports %d guardrail %s: %s; fix them and rerun 'gentle-ai trust check --cwd %s'", n, noun, strings.Join(listed, ", "), root))
	}
	if strings.TrimSpace(opts.risk) == "" {
		missing = append(missing, "the risk summary; pass --risk with 'Risk: none' or the high-risk items this change touches")
	}

	if len(missing) > 0 {
		for _, m := range missing {
			_, _ = fmt.Fprintf(stdout, "missing: %s\n", m)
		}
		parts := "parts are"
		if len(missing) == 1 {
			parts = "part is"
		}
		return trustEvidence{}, fmt.Errorf("trust evidence: %d mandatory %s missing; complete them and rerun 'gentle-ai trust evidence --cwd %s --feature %s --spec %s'", len(missing), parts, root, opts.feature, opts.spec)
	}

	markdown := renderTrustEvidence(opts.feature, head, specRel, proofs, run, runDir, trustDependencyLines(cfg.Environment), strings.TrimSpace(opts.risk))
	state, err := trustStateDir(root)
	if err != nil {
		return trustEvidence{}, err
	}
	dir := filepath.Join(state, "evidence", opts.feature, time.Now().UTC().Format(trustRunTimeLayout))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: create %s: %w; rerun %s", dir, err, rerun)
	}
	if err := os.WriteFile(filepath.Join(dir, "guardrails.json"), check.Bytes(), 0o644); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: write the guardrail report: %w; rerun %s", err, rerun)
	}
	if err := os.WriteFile(filepath.Join(dir, "EVIDENCE.md"), []byte(markdown), 0o644); err != nil {
		return trustEvidence{}, fmt.Errorf("trust evidence: write EVIDENCE.md: %w; rerun %s", err, rerun)
	}
	return trustEvidence{Dir: dir}, nil
}

// latestTrustRun returns the newest run report of feature, or an empty dir
// when there is none.
func latestTrustRun(root, feature string) (trustRunReport, string, error) {
	state, err := trustStateDir(root)
	if err != nil {
		return trustRunReport{}, "", err
	}
	runs := filepath.Join(state, "runs", feature)
	entries, err := os.ReadDir(runs)
	if errors.Is(err, os.ErrNotExist) {
		return trustRunReport{}, "", nil
	}
	if err != nil {
		return trustRunReport{}, "", fmt.Errorf("trust evidence: read %s: %w", runs, err)
	}
	var names []string
	for _, e := range entries {
		if _, err := time.Parse(trustRunTimeLayout, e.Name()); e.IsDir() && err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for i := len(names) - 1; i >= 0; i-- {
		dir := filepath.Join(runs, names[i])
		content, err := os.ReadFile(filepath.Join(dir, "report.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return trustRunReport{}, "", fmt.Errorf("trust evidence: read %s: %w", filepath.Join(dir, "report.json"), err)
		}
		var report trustRunReport
		if err := json.Unmarshal(content, &report); err != nil {
			return trustRunReport{}, "", fmt.Errorf("trust evidence: %s is not a trust run report: %w; rerun 'gentle-ai trust run --cwd %s --feature %s'", filepath.Join(dir, "report.json"), err, root, feature)
		}
		return report, dir, nil
	}
	return trustRunReport{}, "", nil
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

func trustRecordings(r trust.DriverResult) []string {
	var files []string
	for _, a := range r.Artifacts {
		if trust.IsRecording(a) {
			files = append(files, a)
		}
	}
	return files
}

func renderTrustEvidence(feature, commit, specRel string, proofs []trust.SpecProof, run trustRunReport, runDir string, dependencies []string, risk string) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Evidence: %s", feature)
	w("")
	w("Commit `%s`. Built by `gentle-ai trust evidence`; merging stays with a human.", commit)
	w("")
	w("## Specs (%s)", specRel)
	w("")
	for _, p := range proofs {
		if len(p.ProvenBy) > 0 {
			var by []string
			for _, r := range p.ProvenBy {
				by = append(by, fmt.Sprintf("%s (%s)", r.Name, r.Kind))
			}
			w("- [x] %s — proven by %s", p.ID, strings.Join(by, ", "))
		} else {
			w("- [x] %s — not drivable: %s", p.ID, p.Reason)
		}
	}
	w("")
	w("## Feedback loop")
	w("")
	w("Run `%s`: PASS", filepath.Base(runDir))
	w("")
	w("| Driver | Kind | Result | Time |")
	w("| --- | --- | --- | --- |")
	for _, r := range run.Results {
		name := r.Name
		if len(r.Scenarios) > 0 {
			var picked []string
			for dep, scenario := range r.Scenarios {
				picked = append(picked, dep+": "+scenario)
			}
			sort.Strings(picked)
			name += " (scenario " + strings.Join(picked, ", ") + ")"
		}
		w("| %s | %s | PASS | %.1fs |", name, r.Kind, r.Seconds)
	}
	w("")
	w("## Recordings")
	w("")
	recorded := false
	for _, r := range run.Results {
		var rel []string
		for _, f := range trustRecordings(r) {
			if p, err := filepath.Rel(runDir, f); err == nil {
				f = filepath.ToSlash(p)
			}
			rel = append(rel, "`"+f+"`")
		}
		if len(rel) > 0 {
			recorded = true
			w("- %s: %s", r.Name, strings.Join(rel, ", "))
		}
	}
	if recorded {
		w("")
		w("Paths are relative to the run folder. In CI they are in the `gentle-trust-evidence` artifact.")
	} else {
		w("No driver of this change has screens to record.")
	}
	w("")
	if len(dependencies) > 0 {
		w("## Dependencies")
		w("")
		for _, line := range dependencies {
			w("%s", line)
		}
		w("")
	}
	w("## Guardrails")
	w("")
	w("trust check: 0 guardrail violations")
	w("")
	w("## Risk")
	w("")
	w("%s", risk)
	return b.String()
}
