package trust

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// validateArtifactGlobs checks the project-relative patterns a command driver
// collects evidence with.
func validateArtifactGlobs(name string, globs []string) error {
	for _, glob := range globs {
		clean := path.Clean(glob)
		if glob == "" || path.IsAbs(glob) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("drivers: %s artifacts must be project-relative, got %q", name, glob)
		}
		for _, segment := range strings.Split(clean, "/") {
			if _, err := path.Match(segment, ""); err != nil {
				return fmt.Errorf("drivers: %s has an invalid artifacts pattern %q: %v", name, glob, err)
			}
		}
	}
	return nil
}

// collectArtifacts copies the files under root that match globs and changed
// since start into dest, keeping their project-relative paths. It never walks
// into skip (the run's artifact folder) or .git, and reports each glob that
// matched nothing new in the log.
func collectArtifacts(root, skip, dest string, globs []string, since time.Time, log io.Writer) []string {
	if len(globs) == 0 {
		return nil
	}
	matched := map[string]bool{}
	hits := make([]bool, len(globs))
	_ = filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(root, file)
		if relErr != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if entry.Name() == ".git" || filepath.Clean(file) == filepath.Clean(skip) {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil || info.ModTime().Before(since) {
			return nil
		}
		for i, glob := range globs {
			if globMatch(strings.Split(path.Clean(glob), "/"), strings.Split(rel, "/")) {
				hits[i] = true
				matched[rel] = true
			}
		}
		return nil
	})
	for i, glob := range globs {
		if !hits[i] {
			fmt.Fprintf(log, "artifacts: no new file matched %s\n", glob)
		}
	}
	rels := make([]string, 0, len(matched))
	for rel := range matched {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	var copied []string
	for _, rel := range rels {
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if err := copyFile(filepath.Join(root, filepath.FromSlash(rel)), target); err != nil {
			fmt.Fprintf(log, "artifacts: copy %s: %v\n", rel, err)
			continue
		}
		copied = append(copied, target)
	}
	return copied
}

// globMatch matches path segments, where ** stands for any number of them.
func globMatch(pattern, name []string) bool {
	if len(pattern) == 0 {
		return len(name) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(name); i++ {
			if globMatch(pattern[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], name[0])
	return err == nil && ok && globMatch(pattern[1:], name[1:])
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
