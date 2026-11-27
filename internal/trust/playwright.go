package trust

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DriverPlaywright runs a Playwright spec of the project with video,
// screenshots and trace always on.
const DriverPlaywright = "playwright"

var playwrightTools toolRunner = osTools{}

var playwrightConfigNames = []string{"playwright.config.ts", "playwright.config.mts", "playwright.config.cts", "playwright.config.js", "playwright.config.mjs", "playwright.config.cjs"}

type playwrightDriver struct{}

func (playwrightDriver) Run(ctx context.Context, req RunRequest) DriverResult {
	logPath := filepath.Join(req.ArtifactDir, req.Spec.Name+".log")
	var log bytes.Buffer
	result := drivePlaywright(ctx, req, &log)
	if err := os.WriteFile(logPath, log.Bytes(), 0o644); err == nil {
		result.Artifacts = append([]string{logPath}, result.Artifacts...)
	}
	return result
}

func drivePlaywright(ctx context.Context, req RunRequest, log *bytes.Buffer) DriverResult {
	spec := req.Spec
	appDir := filepath.Join(req.Root, filepath.FromSlash(spec.App))
	if _, err := os.Stat(filepath.Join(appDir, "node_modules", "@playwright", "test", "package.json")); err != nil {
		return DriverResult{Detail: fmt.Sprintf("@playwright/test is not installed in %s; run 'npm ci' (or 'npm install') there and 'npx playwright install chromium'", spec.App)}
	}
	test, err := filepath.Rel(appDir, filepath.Join(req.Root, filepath.FromSlash(spec.Flow)))
	if err != nil || strings.HasPrefix(test, "..") {
		return DriverResult{Detail: fmt.Sprintf("flow %s is not inside app %s", spec.Flow, spec.App)}
	}
	test = filepath.ToSlash(test)
	results := filepath.Join(req.ArtifactDir, spec.Name+"-results")
	wrapperName := ".gtrust-" + spec.Name + ".playwright.config.ts"
	wrapperPath := filepath.Join(appDir, wrapperName)
	if err := os.WriteFile(wrapperPath, []byte(playwrightWrapper(appDir, results)), 0o644); err != nil {
		return DriverResult{Detail: fmt.Sprintf("write %s: %v", wrapperPath, err)}
	}
	defer os.Remove(wrapperPath)

	junit := filepath.Join(req.ArtifactDir, spec.Name+"-junit.xml")
	env := []string{"PLAYWRIGHT_JUNIT_OUTPUT_NAME=" + junit, "CI=1"}
	for _, key := range sortedEnvKeys(req.Env) {
		env = append(env, key+"="+req.Env[key])
	}
	args := []string{"--no-install", "playwright", "test", test, "--config", wrapperName, "--reporter=line,junit"}
	fmt.Fprintf(log, "$ npx %s\n", strings.Join(args, " "))
	out, runErr := playwrightTools.Run(ctx, appDir, env, "npx", args...)
	log.Write(out)

	artifacts := []string{}
	if _, err := os.Stat(junit); err == nil {
		artifacts = append(artifacts, junit)
	}
	artifacts = append(artifacts, playwrightEvidence(results)...)
	if runErr != nil {
		return DriverResult{Detail: fmt.Sprintf("playwright test %s failed: %v", test, runErr), Artifacts: artifacts}
	}
	return DriverResult{Passed: true, Artifacts: artifacts}
}

// playwrightWrapper extends the project's config, so its projects, base URL
// and web server still apply, and forces the evidence on.
func playwrightWrapper(appDir, results string) string {
	evidence := `video: "on", screenshot: "on", trace: "on"`
	outputDir := strconv.Quote(filepath.ToSlash(results))
	for _, name := range playwrightConfigNames {
		if _, err := os.Stat(filepath.Join(appDir, name)); err == nil {
			module := "./" + strings.TrimSuffix(name, filepath.Ext(name))
			return fmt.Sprintf(`import base from %s;

const evidence = { %s };

export default {
  ...base,
  outputDir: %s,
  use: { ...(base.use ?? {}), ...evidence },
  projects: base.projects?.map((project) => ({ ...project, use: { ...(project.use ?? {}), ...evidence } })),
};
`, strconv.Quote(module), evidence, outputDir)
		}
	}
	return fmt.Sprintf(`export default {
  testDir: ".",
  outputDir: %s,
  use: { %s },
};
`, outputDir, evidence)
}

func playwrightEvidence(results string) []string {
	var files []string
	_ = filepath.WalkDir(results, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		switch filepath.Ext(path) {
		case ".webm", ".png", ".zip":
			files = append(files, path)
		}
		return nil
	})
	sort.Strings(files)
	return files
}
