package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/trust"
)

const trustKitUsage = "usage: gentle-ai trust kit list [--cwd <project-root>] [--json] | gentle-ai trust kit show <stack> | gentle-ai trust kit save <stack> --cwd <project-root> --driver <name> --detect <file>... --file <glob>... [--requires <program>]... [--setup <command>]... [--force] | gentle-ai trust kit apply <stack> --cwd <project-root>"

type trustKitReport struct {
	Schema  string             `json:"schema"`
	Store   string             `json:"store"`
	Kits    []trustKitEntry    `json:"kits"`
	Skipped []trust.KitProblem `json:"skipped"`
}

type trustKitEntry struct {
	Stack    string   `json:"stack"`
	Detect   []string `json:"detect"`
	Requires []string `json:"requires"`
	Driver   string   `json:"driver"`
	Kind     string   `json:"kind"`
	Fits     bool     `json:"fits"`
}

func runTrustKit(args []string, stdout io.Writer) error {
	if len(args) < 2 {
		return errors.New(trustKitUsage)
	}
	switch args[1] {
	case "list":
		return runTrustKitList(args[2:], stdout)
	case "show":
		if len(args) != 3 {
			return errors.New(trustKitUsage)
		}
		return runTrustKitShow(args[2], stdout)
	case "save":
		return runTrustKitSave(args[2:], stdout)
	case "apply":
		if len(args) != 5 || args[3] != "--cwd" || strings.TrimSpace(args[4]) == "" {
			return errors.New(trustKitUsage)
		}
		return runTrustKitApply(args[2], args[4], stdout)
	}
	return errors.New(trustKitUsage)
}

func runTrustKitList(args []string, stdout io.Writer) error {
	var cwd string
	var asJSON bool
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--json":
			asJSON = true
		case args[i] == "--cwd" && i+1 < len(args) && strings.TrimSpace(args[i+1]) != "":
			cwd = args[i+1]
			i++
		default:
			return errors.New(trustKitUsage)
		}
	}
	var root string
	if cwd != "" {
		var err error
		if root, err = trustProjectRoot(cwd); err != nil {
			return err
		}
	}
	store, err := trust.KitStoreDir()
	if err != nil {
		return err
	}
	kits, problems, err := trust.ListKits()
	if err != nil {
		return err
	}
	report := trustKitReport{Schema: "gentle-ai.trust-kits/v1", Store: store, Kits: []trustKitEntry{}, Skipped: []trust.KitProblem{}}
	report.Skipped = append(report.Skipped, problems...)
	for _, kit := range kits {
		entry := trustKitEntry{Stack: kit.Stack, Detect: kit.Detect, Requires: kit.Requires, Driver: kit.Driver.Name, Kind: kit.Driver.Kind}
		if entry.Requires == nil {
			entry.Requires = []string{}
		}
		entry.Fits = root != "" && len(trust.KitFits(kit, root)) == 0
		report.Kits = append(report.Kits, entry)
	}
	if asJSON {
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, string(encoded))
		return nil
	}
	for _, problem := range report.Skipped {
		_, _ = fmt.Fprintf(stdout, "warning: skipped kit %s: %s\n", problem.Stack, problem.Error)
	}
	if len(report.Kits) == 0 {
		_, _ = fmt.Fprintf(stdout, "trust kit: no stack kits yet in %s; save one from a project whose driver works with 'gentle-ai trust kit save <stack> --cwd <project-root> ...'\n", store)
		return nil
	}
	_, _ = fmt.Fprintf(stdout, "trust kits in %s:\n", store)
	for _, entry := range report.Kits {
		line := fmt.Sprintf("  %s  %s driver %s  detect: %s", entry.Stack, entry.Kind, entry.Driver, strings.Join(entry.Detect, ", "))
		if entry.Fits {
			line += "  (fits this project: 'gentle-ai trust kit apply " + entry.Stack + " --cwd " + root + "')"
		}
		_, _ = fmt.Fprintln(stdout, line)
	}
	return nil
}

func runTrustKitShow(stack string, stdout io.Writer) error {
	_, dir, err := trust.LoadKit(stack)
	if err != nil {
		return err
	}
	content, err := os.ReadFile(filepath.Join(dir, "kit.yaml"))
	if err != nil {
		return fmt.Errorf("trust kit: read %s: %w", dir, err)
	}
	_, _ = fmt.Fprintf(stdout, "# %s\n%s", dir, content)
	return nil
}

func runTrustKitSave(args []string, stdout io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "--") {
		return errors.New(trustKitUsage)
	}
	req := trust.KitSave{Stack: args[0]}
	var cwd string
	for i := 1; i < len(args); i++ {
		if args[i] == "--force" {
			req.Force = true
			continue
		}
		if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
			return errors.New(trustKitUsage)
		}
		value := args[i+1]
		switch args[i] {
		case "--cwd":
			cwd = value
		case "--driver":
			req.Driver = value
		case "--detect":
			req.Detect = append(req.Detect, value)
		case "--file":
			req.Files = append(req.Files, value)
		case "--requires":
			req.Requires = append(req.Requires, value)
		case "--setup":
			req.Setup = append(req.Setup, value)
		default:
			return errors.New(trustKitUsage)
		}
		i++
	}
	if cwd == "" || req.Driver == "" {
		return errors.New(trustKitUsage)
	}
	root, err := trustProjectRoot(cwd)
	if err != nil {
		return err
	}
	req.Root = root
	cfg, found, err := trust.Load(root)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("trust kit: %s has no %s; run 'gentle-ai trust init --cwd %s' and add the driver first", root, trust.ConfigRelPath, root)
	}
	kit, err := trust.SaveKit(req, cfg)
	if err != nil {
		return err
	}
	store, _ := trust.KitStoreDir()
	_, _ = fmt.Fprintf(stdout, "trust kit: saved %s (%d files, %s driver %s) in %s\n", kit.Stack, len(kit.Files), kit.Driver.Kind, kit.Driver.Name, store)
	return nil
}

func runTrustKitApply(stack, cwd string, stdout io.Writer) error {
	root, err := trustProjectRoot(cwd)
	if err != nil {
		return err
	}
	applied, err := trust.ApplyKit(stack, root)
	if err != nil {
		return err
	}
	for _, marker := range applied.Unfit {
		_, _ = fmt.Fprintf(stdout, "warning: this project has no %s; the %s kit may not fit it\n", marker, stack)
	}
	if len(applied.Missing) > 0 {
		_, _ = fmt.Fprintf(stdout, "warning: missing on PATH: %s; install it before running the driver\n", strings.Join(applied.Missing, ", "))
	}
	for _, rel := range applied.Added {
		_, _ = fmt.Fprintf(stdout, "added %s\n", rel)
	}
	for _, rel := range applied.Unchanged {
		_, _ = fmt.Fprintf(stdout, "unchanged %s\n", rel)
	}
	for _, rel := range applied.Kept {
		_, _ = fmt.Fprintf(stdout, "kept %s (the project already has it)\n", rel)
	}
	skipped := make([]string, 0, len(applied.Skipped))
	for rel := range applied.Skipped {
		skipped = append(skipped, rel)
	}
	sort.Strings(skipped)
	for _, rel := range skipped {
		_, _ = fmt.Fprintf(stdout, "skipped %s (%s is a symlink in the project)\n", rel, applied.Skipped[rel])
	}
	for _, command := range applied.Kit.Setup {
		_, _ = fmt.Fprintf(stdout, "setup: %s\n", command)
	}
	entry, err := trust.DriverEntryYAML(applied.Kit.Driver)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "add this driver under drivers: in %s, adapt its paths to the project, then run 'gentle-ai trust run --cwd %s --feature <name>':\n%s", trust.ConfigRelPath, root, entry)
	return nil
}
