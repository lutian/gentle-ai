package trust

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// dedupeSkillBytes caps how much of each existing skill the dedupe agent reads.
const dedupeSkillBytes = 4000

type existingSkill struct {
	dir, name string
	content   []byte
}

// skillFrontmatter returns the name and description of a SKILL.md.
func skillFrontmatter(content []byte) (name, description string) {
	scanner := bufio.NewScanner(bytes.NewReader(content))
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return "", ""
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			break
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(key) {
		case "name":
			name = value
		case "description":
			description = value
		}
	}
	return name, description
}

// isNewSkill reports whether the skill folder rel has no SKILL.md at HEAD.
func isNewSkill(ctx context.Context, root, rel string) bool {
	return exec.CommandContext(ctx, "git", "-C", root, "cat-file", "-e", "HEAD:"+rel+"/"+SkillFileName).Run() != nil
}

func otherSkills(ctx context.Context, root, rel string) ([]existingSkill, error) {
	listed, err := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("list the project's skills: %w", err)
	}
	var skills []existingSkill
	for _, file := range strings.Split(string(listed), "\x00") {
		if !IsSkillFile(file) || path.Dir(file) == rel {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			continue
		}
		name, _ := skillFrontmatter(content)
		if name == "" {
			name = path.Base(path.Dir(file))
		}
		skills = append(skills, existingSkill{dir: path.Dir(file), name: name, content: content})
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].dir < skills[j].dir })
	return skills, nil
}

// dedupeVerdict is what the dedupe check found for a new skill.
type dedupeVerdict struct {
	rel, name   string
	duplicateOf string // the existing skill doing the same or a similar job
	why         string
	nameUsedBy  string          // an existing skill with the same name, any job
	taken       map[string]bool // every other skill's name
	limited     string          // the usage limit stopped the check
}

// evalMerge records that a duplicate is being merged into an existing skill.
type evalMerge struct {
	into, why, targetHash string
	// renames maps the new skill's files the target also has to the
	// names they get in the target.
	renames map[string]string
}

// dedupeSkill compares a new skill with the project's other skills. Skills
// come from bugs the agents found, so two skills solving the same problem
// mean one failed: a tool-free agent decides whether the new skill does the
// same or a similar job as an existing one, a reused name included.
func dedupeSkill(ctx context.Context, req EvalRequest, content []byte, agents AgentRunner) (dedupeVerdict, error) {
	rel, err := filepath.Rel(req.Root, req.Skill)
	if err != nil {
		return dedupeVerdict{}, fmt.Errorf("place the skill in the project: %w", err)
	}
	verdict := dedupeVerdict{rel: filepath.ToSlash(rel)}
	if !isNewSkill(ctx, req.Root, verdict.rel) {
		return verdict, nil
	}
	others, err := otherSkills(ctx, req.Root, verdict.rel)
	if err != nil || len(others) == 0 {
		return verdict, err
	}
	name, description := skillFrontmatter(content)
	if name == "" {
		name = path.Base(verdict.rel)
	}
	verdict.name = name
	var prompt strings.Builder
	prompt.WriteString("ROLE: dedupe\nSkills in this project come from bugs agents found, each to stop one bug from repeating, so two skills must never solve the same problem. Decide whether the new skill below does the same or a similar job as one of the existing skills; if so they will be merged into the existing one. Different steps for the same outcome still count as the same job.\n" +
		"Reply with only JSON: {\"duplicate_of\": \"<existing skill folder, or empty>\", \"why\": \"...\"}\n\n")
	fmt.Fprintf(&prompt, "## New skill %s\n\nDescription: %s\n\n%s\n", verdict.rel, description, content)
	known := map[string]bool{}
	verdict.taken = map[string]bool{}
	for _, other := range others {
		known[other.dir] = true
		verdict.taken[other.name] = true
		if other.name == name {
			verdict.nameUsedBy = other.dir
			fmt.Fprintf(&prompt, "\nNote: %s already uses the name %s.\n", other.dir, name)
		}
		body := other.content
		if len(body) > dedupeSkillBytes {
			body = body[:dedupeSkillBytes]
		}
		fmt.Fprintf(&prompt, "\n## Existing skill %s\n\n%s\n", other.dir, body)
	}
	result := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: prompt.String()})
	switch result.Status {
	case AgentLimited:
		verdict.limited = result.Reason
		return verdict, nil
	case AgentFailed:
		return dedupeVerdict{}, fmt.Errorf("the dedupe check could not run: %s", result.Reason)
	}
	var answer struct {
		DuplicateOf string `json:"duplicate_of"`
		Why         string `json:"why"`
	}
	if err := json.Unmarshal([]byte(extractJSON(result.Output)), &answer); err != nil {
		return dedupeVerdict{}, fmt.Errorf("the dedupe check did not return a verdict: %s", firstLine(result.Output))
	}
	target := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(answer.DuplicateOf), "./"), "/")
	if target != "" && !known[target] {
		// Agents often answer with the skill's name or folder base instead
		// of its path; accept it when exactly one skill matches.
		var matches []string
		for _, other := range others {
			if other.name == target || path.Base(other.dir) == target {
				matches = append(matches, other.dir)
			}
		}
		if len(matches) == 1 {
			target = matches[0]
		}
	}
	if target != "" && !known[target] {
		return dedupeVerdict{}, fmt.Errorf("the dedupe check named %s, which is not one of the project's skills", target)
	}
	verdict.duplicateOf, verdict.why = target, strings.TrimRight(strings.TrimSpace(answer.Why), ".")
	return verdict, nil
}

// mergeSkills has the coordinator fold the new skill into the existing one
// it duplicates, keeping the existing skill's name.
func mergeSkills(ctx context.Context, req EvalRequest, verdict dedupeVerdict, existing, added []byte, renames map[string]string, agents AgentRunner) (merged []byte, limited string, err error) {
	var moved strings.Builder
	for _, old := range sortedKeys(renames) {
		fmt.Fprintf(&moved, "The file %s of the new skill is now %s, since %s has its own %s with other content; point the merged rules at the right one.\n", old, renames[old], verdict.duplicateOf, old)
	}
	existingName, _ := skillFrontmatter(existing)
	if existingName == "" {
		existingName = path.Base(verdict.duplicateOf)
	}
	result := agents.Run(ctx, AgentRun{Dir: req.Root, Model: req.Model, Timeout: 10 * time.Minute, Prompt: "ROLE: merge\n" +
		"The new skill below does the same or a similar job as the existing skill " + verdict.duplicateOf + " (" + verdict.why + "). Each skill exists to stop a bug from repeating, so only one may stay: merge every rule of the new skill into the existing one, keep the name " + existingName + " and its frontmatter, and drop repetition.\n" +
		moved.String() + "Reply with only the full merged SKILL.md.\n\n## Existing skill " + verdict.duplicateOf + "\n\n" + string(existing) + "\n## New skill " + verdict.rel + "\n\n" + string(added)})
	switch result.Status {
	case AgentLimited:
		return nil, result.Reason, nil
	case AgentFailed:
		return nil, "", fmt.Errorf("the skills could not be merged: %s", result.Reason)
	}
	if err := ctx.Err(); err != nil {
		return nil, "", stoppedEval(err)
	}
	out := stripFence(result.Output)
	if strings.TrimSpace(out) == "" {
		return nil, "", errors.New("the merged skill is empty")
	}
	return []byte(out), "", nil
}

// mergeTargetUnchanged reports whether the skill a paused merge goes into
// still has the content the merge was written from.
func mergeTargetUnchanged(root string, record EvalRecord) bool {
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(record.MergedInto), SkillFileName))
	return err == nil && SkillContentHash(content) == record.TargetHash
}

// supportingFiles lists the regular files of a skill folder besides its
// SKILL.md, relative to the folder.
func supportingFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel != SkillFileName {
			files = append(files, rel)
		}
		return nil
	})
	return files, err
}

// mergeRenames maps each supporting file of from that into already has with
// different content to a free name tagged with the new skill's name, so a
// merge never overwrites the existing skill's file and never stops for it.
func mergeRenames(from, into, newName string) (map[string]string, error) {
	files, err := supportingFiles(from)
	if err != nil {
		return nil, fmt.Errorf("list the files of %s: %w", from, err)
	}
	renames := map[string]string{}
	for _, rel := range files {
		theirs, err := os.ReadFile(filepath.Join(into, rel))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", filepath.Join(into, rel), err)
		}
		ours, err := os.ReadFile(filepath.Join(from, rel))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", filepath.Join(from, rel), err)
		}
		if bytes.Equal(ours, theirs) {
			continue
		}
		ext := filepath.Ext(rel)
		stem := strings.TrimSuffix(rel, ext)
		for n := 1; ; n++ {
			candidate := stem + "." + newName + ext
			if n > 1 {
				candidate = fmt.Sprintf("%s.%s-%d%s", stem, newName, n, ext)
			}
			if _, err := os.Stat(filepath.Join(into, candidate)); errors.Is(err, os.ErrNotExist) {
				if _, err := os.Stat(filepath.Join(from, candidate)); errors.Is(err, os.ErrNotExist) {
					renames[rel] = candidate
					break
				}
			}
		}
	}
	return renames, nil
}

// copySupportingFiles copies the supporting files of from into into, with
// their modes and under their renamed paths, so the merged skill keeps
// every file its rules point to.
func copySupportingFiles(from, into string, renames map[string]string) error {
	files, err := supportingFiles(from)
	if err != nil {
		return err
	}
	for _, rel := range files {
		info, err := os.Stat(filepath.Join(from, rel))
		if err != nil {
			return err
		}
		content, err := os.ReadFile(filepath.Join(from, rel))
		if err != nil {
			return err
		}
		dest := rel
		if renamed, ok := renames[rel]; ok {
			dest = renamed
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(into, dest)), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(into, dest), content, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

// freeSkillName picks a name for a new skill whose name another skill
// already uses: its folder name, or that name with the first free suffix.
func freeSkillName(folder string, taken map[string]bool) string {
	if !taken[folder] {
		return folder
	}
	for n := 2; ; n++ {
		if name := fmt.Sprintf("%s-%d", folder, n); !taken[name] {
			return name
		}
	}
}

// setSkillName rewrites the name in a SKILL.md frontmatter.
func setSkillName(content []byte, name string) []byte {
	lines := strings.SplitAfter(string(content), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return content
	}
	for i := 1; i < len(lines) && strings.TrimSpace(lines[i]) != "---"; i++ {
		if key, _, found := strings.Cut(lines[i], ":"); found && strings.TrimSpace(key) == "name" {
			lines[i] = "name: " + name + "\n"
			return []byte(strings.Join(lines, ""))
		}
	}
	return content
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// SkillName reads the name in a SKILL.md frontmatter.
func SkillName(file string) (string, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	name, _ := skillFrontmatter(content)
	return name, nil
}
