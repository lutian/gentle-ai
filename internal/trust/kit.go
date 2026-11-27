package trust

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// A stack kit is a test base that worked for one project, saved per developer
// outside any repository so the next project with the same stack reuses it.
const (
	KitStoreEnv  = "GENTLE_AI_TRUST_KITS"
	kitFile      = "kit.yaml"
	kitFilesDir  = "files"
	kitVersion   = 1
	kitListUsage = "list them with 'gentle-ai trust kit list'"
)

// Kit describes a saved test base.
type Kit struct {
	Version int    `yaml:"version"`
	Stack   string `yaml:"stack"`
	// Detect lists project-relative files that identify the stack; a kit fits
	// a project that has all of them.
	Detect []string `yaml:"detect"`
	// Requires lists programs the test needs on PATH.
	Requires []string `yaml:"requires,omitempty"`
	// Setup lists commands to run once in a project before the first run.
	Setup  []string   `yaml:"setup,omitempty"`
	Driver DriverSpec `yaml:"driver"`
	// Files are the project-relative paths stored under files/.
	Files []string `yaml:"files"`
}

// KitSave is what a project contributes to a new kit.
type KitSave struct {
	Stack    string
	Root     string
	Driver   string
	Detect   []string
	Files    []string
	Requires []string
	Setup    []string
	Force    bool
}

// KitApplied reports what applying a kit did to a project.
type KitApplied struct {
	Kit       Kit
	Added     []string
	Kept      []string
	Unchanged []string
	// Skipped maps a kit file to the project symlink that kept it from being
	// written, so apply never writes outside the project.
	Skipped map[string]string
	Missing []string
	Unfit   []string
}

// KitStoreDir returns the per-developer kit folder.
func KitStoreDir() (string, error) {
	if dir := os.Getenv(KitStoreEnv); dir != "" {
		return dir, nil
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("trust kit: find the home folder: %w; set %s to a folder for stack kits", err, KitStoreEnv)
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "gentle-ai", "trust", "kits"), nil
}

func validKitStack(stack string) error {
	if !ValidFeatureName(stack) {
		return fmt.Errorf("trust kit: stack %q must use lowercase letters, digits and dashes, such as angular or react-native", stack)
	}
	return nil
}

// LoadKit reads one kit from the store.
func LoadKit(stack string) (Kit, string, error) {
	if err := validKitStack(stack); err != nil {
		return Kit{}, "", err
	}
	store, err := KitStoreDir()
	if err != nil {
		return Kit{}, "", err
	}
	dir := filepath.Join(store, stack)
	content, err := os.ReadFile(filepath.Join(dir, kitFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Kit{}, "", fmt.Errorf("trust kit: no stack kit %s; %s", stack, kitListUsage)
	}
	if err != nil {
		return Kit{}, "", fmt.Errorf("trust kit: read %s: %w", filepath.Join(dir, kitFile), err)
	}
	var kit Kit
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&kit); err != nil {
		return Kit{}, "", fmt.Errorf("trust kit: parse %s: %w; fix it or replace it with 'gentle-ai trust kit save %s ... --force'", filepath.Join(dir, kitFile), err, stack)
	}
	if kit.Stack != stack {
		return Kit{}, "", fmt.Errorf("trust kit: %s names stack %q, want %q; replace it with 'gentle-ai trust kit save %s ... --force'", filepath.Join(dir, kitFile), kit.Stack, stack, stack)
	}
	return kit, dir, nil
}

// KitProblem names a kit the store holds but cannot read.
type KitProblem struct {
	Stack string `json:"stack"`
	Error string `json:"error"`
}

// ListKits returns every readable kit in the store, sorted by stack, and the
// kits it had to skip.
func ListKits() ([]Kit, []KitProblem, error) {
	store, err := KitStoreDir()
	if err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(store)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("trust kit: read %s: %w", store, err)
	}
	var kits []Kit
	var problems []KitProblem
	for _, entry := range entries {
		if !entry.IsDir() || !ValidFeatureName(entry.Name()) {
			continue
		}
		kit, _, err := LoadKit(entry.Name())
		if err != nil {
			problems = append(problems, KitProblem{Stack: entry.Name(), Error: err.Error()})
			continue
		}
		kits = append(kits, kit)
	}
	sort.Slice(kits, func(i, j int) bool { return kits[i].Stack < kits[j].Stack })
	return kits, problems, nil
}

// KitFits reports the detection files a project lacks; none means it fits.
func KitFits(kit Kit, root string) []string {
	var lacking []string
	for _, marker := range kit.Detect {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(marker))); err != nil {
			lacking = append(lacking, marker)
		}
	}
	return lacking
}

func validRelGlob(glob string) error {
	clean := path.Clean(glob)
	if glob == "" || path.IsAbs(glob) || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("must be project-relative, got %q", glob)
	}
	for _, segment := range strings.Split(clean, "/") {
		if _, err := path.Match(segment, ""); err != nil {
			return fmt.Errorf("invalid pattern %q: %v", glob, err)
		}
	}
	return nil
}

// SaveKit stores a project's test base as a kit.
func SaveKit(req KitSave, cfg Config) (Kit, error) {
	if err := validKitStack(req.Stack); err != nil {
		return Kit{}, err
	}
	if len(req.Detect) == 0 {
		return Kit{}, errors.New("trust kit: save needs at least one --detect file that identifies the stack, such as --detect angular.json")
	}
	if len(req.Files) == 0 {
		return Kit{}, errors.New("trust kit: save needs at least one --file glob of the test base, such as --file 'e2e/**/*.ts'")
	}
	var driver *DriverSpec
	names := []string{}
	for i := range cfg.Drivers {
		names = append(names, cfg.Drivers[i].Name)
		if cfg.Drivers[i].Name == req.Driver {
			driver = &cfg.Drivers[i]
		}
	}
	if driver == nil {
		return Kit{}, fmt.Errorf("trust kit: no driver %q in %s (drivers: %s); add it there and check it with 'gentle-ai trust run --cwd %s --feature <name>' first", req.Driver, ConfigRelPath, strings.Join(names, ", "), req.Root)
	}
	for _, marker := range req.Detect {
		if err := validRelGlob(marker); err != nil {
			return Kit{}, fmt.Errorf("trust kit: --detect %v", err)
		}
		if _, err := os.Stat(filepath.Join(req.Root, filepath.FromSlash(marker))); err != nil {
			return Kit{}, fmt.Errorf("trust kit: --detect %s is not in the project; pass a file this stack always has", marker)
		}
	}
	files, err := matchProjectFiles(req.Root, req.Files)
	if err != nil {
		return Kit{}, err
	}
	store, err := KitStoreDir()
	if err != nil {
		return Kit{}, err
	}
	target := filepath.Join(store, req.Stack)
	if _, err := os.Stat(target); err == nil && !req.Force {
		return Kit{}, fmt.Errorf("trust kit: kit %s already exists; see it with 'gentle-ai trust kit show %s' or replace it by rerunning save with --force", req.Stack, req.Stack)
	}
	kit := Kit{Version: kitVersion, Stack: req.Stack, Detect: req.Detect, Requires: req.Requires, Setup: req.Setup, Driver: *driver, Files: files}
	if err := os.MkdirAll(store, 0o755); err != nil {
		return Kit{}, fmt.Errorf("trust kit: create %s: %w", store, err)
	}
	staging, err := os.MkdirTemp(store, "."+req.Stack+"-save-")
	if err != nil {
		return Kit{}, fmt.Errorf("trust kit: create a staging folder in %s: %w", store, err)
	}
	defer os.RemoveAll(staging)
	for _, rel := range files {
		if err := copyFile(filepath.Join(req.Root, filepath.FromSlash(rel)), filepath.Join(staging, kitFilesDir, filepath.FromSlash(rel))); err != nil {
			return Kit{}, fmt.Errorf("trust kit: copy %s: %w", rel, err)
		}
	}
	encoded, err := yaml.Marshal(kit)
	if err != nil {
		return Kit{}, err
	}
	if err := os.WriteFile(filepath.Join(staging, kitFile), encoded, 0o644); err != nil {
		return Kit{}, fmt.Errorf("trust kit: write %s: %w", kitFile, err)
	}
	var previous string
	if _, err := os.Stat(target); err == nil {
		previous = staging + ".previous"
		if err := os.Rename(target, previous); err != nil {
			return Kit{}, fmt.Errorf("trust kit: move the old kit %s aside: %w", target, err)
		}
	}
	if err := os.Rename(staging, target); err != nil {
		if previous != "" {
			_ = os.Rename(previous, target)
		}
		return Kit{}, fmt.Errorf("trust kit: install %s: %w", target, err)
	}
	if previous != "" {
		_ = os.RemoveAll(previous)
	}
	return kit, nil
}

// matchProjectFiles expands the globs over the project's regular files,
// skipping .git and node_modules; every glob must match.
func matchProjectFiles(root string, globs []string) ([]string, error) {
	patterns := make([][]string, len(globs))
	for i, glob := range globs {
		if err := validRelGlob(glob); err != nil {
			return nil, fmt.Errorf("trust kit: --file %v", err)
		}
		patterns[i] = strings.Split(path.Clean(glob), "/")
	}
	hits := make([]bool, len(globs))
	found := map[string]bool{}
	err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); file != root && (name == ".git" || name == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		segments := strings.Split(filepath.ToSlash(rel), "/")
		for i, pattern := range patterns {
			if globMatch(pattern, segments) {
				hits[i] = true
				found[filepath.ToSlash(rel)] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("trust kit: read the project files: %w", err)
	}
	for i, glob := range globs {
		if !hits[i] {
			return nil, fmt.Errorf("trust kit: --file %s matched no file; fix the glob (it is relative to the project root)", glob)
		}
	}
	files := make([]string, 0, len(found))
	for rel := range found {
		files = append(files, rel)
	}
	sort.Strings(files)
	return files, nil
}

// ApplyKit copies a kit's files into a project without replacing any file the
// project already has.
func ApplyKit(stack, root string) (KitApplied, error) {
	kit, dir, err := LoadKit(stack)
	if err != nil {
		return KitApplied{}, err
	}
	applied := KitApplied{Kit: kit, Unfit: KitFits(kit, root)}
	for _, program := range kit.Requires {
		if _, err := exec.LookPath(program); err != nil {
			applied.Missing = append(applied.Missing, program)
		}
	}
	for _, rel := range kit.Files {
		if err := validRelGlob(rel); err != nil {
			return applied, fmt.Errorf("trust kit: %s lists a file that %v; replace the kit with 'gentle-ai trust kit save %s ... --force'", filepath.Join(dir, kitFile), err, stack)
		}
		src := filepath.Join(dir, kitFilesDir, filepath.FromSlash(rel))
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if link, err := projectSymlink(root, rel); err != nil {
			return applied, fmt.Errorf("trust kit: inspect %s: %w; fix it and rerun 'gentle-ai trust kit apply %s --cwd %s'", dst, err, stack, root)
		} else if link != "" {
			if applied.Skipped == nil {
				applied.Skipped = map[string]string{}
			}
			applied.Skipped[rel] = link
			continue
		}
		if existing, err := os.ReadFile(dst); err == nil {
			stored, readErr := os.ReadFile(src)
			if readErr == nil && bytes.Equal(existing, stored) {
				applied.Unchanged = append(applied.Unchanged, rel)
			} else {
				applied.Kept = append(applied.Kept, rel)
			}
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return applied, fmt.Errorf("trust kit: read %s: %w", dst, err)
		}
		if err := copyFile(src, dst); err != nil {
			return applied, fmt.Errorf("trust kit: copy %s: %w; fix it and rerun 'gentle-ai trust kit apply %s --cwd %s'", rel, err, stack, root)
		}
		applied.Added = append(applied.Added, rel)
	}
	return applied, nil
}

// projectSymlink returns the first part of rel, inside root, that is a
// symlink (dangling ones included), or "" when the path has none.
func projectSymlink(root, rel string) (string, error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(sub)))
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return sub, nil
		}
	}
	return "", nil
}

// DriverEntryYAML renders a driver as the list item to paste under drivers.
func DriverEntryYAML(d DriverSpec) (string, error) {
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode([]DriverSpec{d}); err != nil {
		return "", err
	}
	return out.String(), encoder.Close()
}
