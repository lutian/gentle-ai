package cli

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const (
	trustCIUsage        = "usage: gentle-ai trust ci init --cwd <project-root> [--gentle-ai-repo <https-url>] [--gentle-ai-ref <branch-or-tag>] [--force]"
	trustCIWorkflowPath = ".github/workflows/gentle-trust.yml"
	trustCIFeature      = "ci"
	trustCIDefaultRepo  = "https://github.com/Gentleman-Programming/gentle-ai"
	trustCIDefaultRef   = "main"
	// trustCISetupMinutes covers checkout, the gentle-ai build and toolchain
	// installs; trustCIMinJobMinutes keeps small projects at an hour.
	trustCISetupMinutes  = 30
	trustCIMinJobMinutes = 60
	// trustCIAndroidAPILevel is the emulator image the runner boots; 35 is
	// Android 15, current on GitHub's ubuntu runners.
	trustCIAndroidAPILevel = 35
)

var (
	trustCIRefPattern  = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)
	trustCIRepoPattern = regexp.MustCompile(`^https://[A-Za-z0-9._~:/%+-]+$`)
	// trustCIPathPattern keeps folder names that YAML and the shell read literally.
	trustCIPathPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

func runTrustCI(args []string, stdout io.Writer) error {
	if len(args) < 4 || args[1] != "init" || args[2] != "--cwd" || strings.TrimSpace(args[3]) == "" {
		return errors.New(trustCIUsage)
	}
	repo, ref, force := trustCIDefaultRepo, trustCIDefaultRef, false
	rest := args[4:]
	for i := 0; i < len(rest); i++ {
		switch {
		case rest[i] == "--force":
			force = true
		case rest[i] == "--gentle-ai-repo" && i+1 < len(rest):
			repo = rest[i+1]
			i++
		case rest[i] == "--gentle-ai-ref" && i+1 < len(rest):
			ref = rest[i+1]
			i++
		default:
			return errors.New(trustCIUsage)
		}
	}
	if !trustCIRepoPattern.MatchString(repo) {
		return fmt.Errorf("trust ci: --gentle-ai-repo must be an https git URL without credentials, got %q; rerun 'gentle-ai trust ci init --cwd %s --gentle-ai-repo https://github.com/<owner>/gentle-ai'", repo, args[3])
	}
	if !trustCIRefPattern.MatchString(ref) || strings.Contains(ref, "..") {
		return fmt.Errorf("trust ci: --gentle-ai-ref must be a branch or tag name, got %q; rerun 'gentle-ai trust ci init --cwd %s --gentle-ai-ref <branch-or-tag>'", ref, args[3])
	}
	root, err := trustProjectRoot(args[3])
	if err != nil {
		return err
	}
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found || !cfg.Enabled {
		return fmt.Errorf("trust ci: the trust layer is not enabled in %s; run 'gentle-ai trust init --cwd %s' and add drivers first", root, root)
	}
	if len(cfg.Drivers) == 0 {
		return fmt.Errorf("trust ci: %s has no drivers to run in CI; add them under drivers: and check them with 'gentle-ai trust run --cwd %s --feature <name>'", trust.ConfigRelPath, root)
	}
	for _, d := range cfg.Drivers {
		if d.Kind == trust.DriverPlaywright && !trustCIPathPattern.MatchString(d.App) {
			return fmt.Errorf("trust ci: playwright driver %s has app %q, which the workflow cannot hold safely; use a folder path of letters, digits, '.', '_', '-' and '/' in %s and rerun 'gentle-ai trust ci init --cwd %s'", d.Name, d.App, trust.ConfigRelPath, root)
		}
	}
	target := filepath.Join(root, filepath.FromSlash(trustCIWorkflowPath))
	for _, rel := range []string{".github", ".github/workflows", trustCIWorkflowPath} {
		if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("trust ci: %s is a symlink, so the workflow could land outside the project; replace it with a real folder or file and rerun 'gentle-ai trust ci init --cwd %s'", rel, root)
		}
	}
	if _, err := os.Lstat(target); err == nil && !force {
		return fmt.Errorf("trust ci: %s already exists; review it, or rerun 'gentle-ai trust ci init --cwd %s --force' to replace it", trustCIWorkflowPath, root)
	}
	// Command drivers bring their own toolchain: the workflow names them by
	// their validated names, and the output also shows each program when it
	// is plain enough to print.
	var commands, described []string
	for _, d := range cfg.Drivers {
		if d.Kind != trust.DriverCommand {
			continue
		}
		commands = append(commands, d.Name)
		if trustCIPathPattern.MatchString(d.Run[0]) {
			described = append(described, fmt.Sprintf("%s (%s)", d.Name, d.Run[0]))
		} else {
			described = append(described, d.Name)
		}
	}
	workflow := trustCIWorkflow(cfg, repo, ref, commands)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("trust ci: create %s: %w", filepath.Dir(target), err)
	}
	if err := os.WriteFile(target, []byte(workflow), 0o644); err != nil {
		return fmt.Errorf("trust ci: write %s: %w", target, err)
	}
	_, _ = fmt.Fprintf(stdout, "trust ci: wrote %s (gentle-ai from %s at %s); commit it to run the drivers on every pull request\n", trustCIWorkflowPath, repo, ref)
	if len(described) > 0 {
		_, _ = fmt.Fprintf(stdout, "warning: add the toolchain for command drivers to the workflow: %s\n", strings.Join(described, ", "))
	}
	return nil
}

// trustCIWorkflow renders the GitHub Actions workflow for the configured
// drivers.
// Only validated values reach it: driver names, app folders matching
// trustCIPathPattern, and the checked repository and ref, which are quoted.
func trustCIWorkflow(cfg trust.Config, repo, ref string, commands []string) string {
	var apps []string
	seenApp := map[string]bool{}
	var android bool
	var budget time.Duration
	for _, d := range cfg.Drivers {
		budget += d.RunTimeout()
		switch d.Kind {
		case trust.DriverPlaywright:
			app := path.Clean(d.App)
			if !seenApp[app] {
				seenApp[app] = true
				apps = append(apps, app)
			}
		case trust.DriverAndroid:
			android = true
		}
	}
	sort.Strings(apps)
	run := "gentle-ai trust run --cwd . --feature " + trustCIFeature + " --json > trust-run.json"

	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	w("# Generated by 'gentle-ai trust ci init'. It checks the guardrails, runs every")
	w("# trust driver, and uploads the evidence as the gentle-trust-evidence artifact.")
	w("name: gentle-trust")
	w("")
	w("on:")
	w("  pull_request:")
	w("  workflow_dispatch:")
	w("")
	w("permissions:")
	w("  contents: read")
	w("")
	w("jobs:")
	w("  trust:")
	w("    runs-on: ubuntu-latest")
	w("    timeout-minutes: %d", trustCIJobMinutes(budget))
	w("    env:")
	w("      GENTLE_AI_REPO: %s", strconv.Quote(repo))
	w("      GENTLE_AI_REF: %s", strconv.Quote(ref))
	w("    steps:")
	w("      - name: Check out")
	w("        uses: actions/checkout@v4")
	w("        with:")
	w("          fetch-depth: 0")
	w("      - name: Set up Go")
	w("        uses: actions/setup-go@v5")
	w("        with:")
	w("          go-version: stable")
	w("      - name: Install gentle-ai")
	w("        run: |")
	w("          git clone --depth 1 --branch \"$GENTLE_AI_REF\" \"$GENTLE_AI_REPO\" \"$RUNNER_TEMP/gentle-ai\"")
	w("          (cd \"$RUNNER_TEMP/gentle-ai\" && go build -o \"$RUNNER_TEMP/bin/gentle-ai\" ./cmd/gentle-ai)")
	w("          echo \"$RUNNER_TEMP/bin\" >> \"$GITHUB_PATH\"")
	if len(apps) > 0 {
		w("      - name: Set up Node")
		w("        uses: actions/setup-node@v4")
		w("        with:")
		w("          node-version: lts/*")
		for _, app := range apps {
			w("      - name: Install Playwright in %s", app)
			w("        working-directory: %s", strconv.Quote(app))
			w("        run: |")
			w("          if [ -f package-lock.json ]; then npm ci; else npm install; fi")
			w("          npx playwright install --with-deps chromium")
		}
	}
	if android {
		w("      - name: Set up Java")
		w("        uses: actions/setup-java@v4")
		w("        with:")
		w("          distribution: temurin")
		w("          java-version: \"17\"")
		w("      - name: Install Maestro")
		w("        run: |")
		w("          curl -fsSL \"https://get.maestro.mobile.dev\" | bash")
		w("          echo \"$HOME/.maestro/bin\" >> \"$GITHUB_PATH\"")
		w("      - name: Enable KVM")
		w("        run: |")
		w("          echo 'KERNEL==\"kvm\", GROUP=\"kvm\", MODE=\"0666\", OPTIONS+=\"static_node=kvm\"' | sudo tee /etc/udev/rules.d/99-kvm4all.rules")
		w("          sudo udevadm control --reload-rules")
		w("          sudo udevadm trigger --name-match=kvm")
		w("          ls -l /dev/kvm")
	}
	if len(commands) > 0 {
		w("      # Set up what these command drivers need: %s", strings.Join(commands, ", "))
	}
	w("      - name: Check the guardrails")
	w("        env:")
	w("          BASE_SHA: ${{ github.event.pull_request.base.sha }}")
	w("        run: |")
	w("          if [ -n \"$BASE_SHA\" ]; then")
	w("            gentle-ai trust check --cwd . --base-ref \"$BASE_SHA\"")
	w("          else")
	w("            gentle-ai trust check --cwd .")
	w("          fi")
	if cfg.Environment.Compose != "" {
		w("      - name: Start the environment")
		w("        run: gentle-ai trust env up --cwd . --feature %s", trustCIFeature)
	}
	w("      - name: Run the drivers")
	if android {
		w("        uses: reactivecircus/android-emulator-runner@v2")
		w("        with:")
		w("          api-level: %d", trustCIAndroidAPILevel)
		w("          arch: x86_64")
		w("          target: google_apis")
		w("          disable-animations: true")
		w("          script: %s", run)
	} else {
		w("        run: %s", run)
	}
	w("      - name: Collect evidence")
	w("        if: always()")
	w("        run: |")
	w("          mkdir -p trust-evidence")
	w("          runs=\"$(git rev-parse --git-path gentle-ai/trust/runs/%s)\"", trustCIFeature)
	w("          if [ -d \"$runs\" ]; then cp -R \"$runs\"/. trust-evidence/; fi")
	w("          if [ -f trust-run.json ]; then cp trust-run.json trust-evidence/; fi")
	w("      - name: Upload evidence")
	w("        if: always()")
	w("        uses: actions/upload-artifact@v4")
	w("        with:")
	w("          name: gentle-trust-evidence")
	w("          path: trust-evidence")
	w("          if-no-files-found: warn")
	w("          retention-days: 30")
	if cfg.Environment.Compose != "" {
		w("      - name: Stop the environment")
		w("        if: always()")
		w("        run: gentle-ai trust env down --cwd . --feature %s", trustCIFeature)
	}
	return b.String()
}

// trustCIJobMinutes leaves the drivers, which run one after another, their
// whole timeout plus trustCISetupMinutes for checkout and toolchain installs.
func trustCIJobMinutes(drivers time.Duration) int {
	minutes := int(math.Ceil(drivers.Minutes())) + trustCISetupMinutes
	if minutes < trustCIMinJobMinutes {
		return trustCIMinJobMinutes
	}
	return minutes
}
