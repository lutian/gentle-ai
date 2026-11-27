package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeGH struct {
	calls [][]string
	body  string
	fail  bool
}

func useFakeGH(t *testing.T) *fakeGH {
	t.Helper()
	fake := &fakeGH{}
	previous := trustPRCommand
	trustPRCommand = func(dir string, name string, args ...string) ([]byte, error) {
		fake.calls = append(fake.calls, append([]string{name}, args...))
		for i, arg := range args {
			if arg == "--body-file" {
				content, _ := os.ReadFile(args[i+1])
				fake.body = string(content)
			}
		}
		if fake.fail {
			return []byte("gh: not logged in"), errors.New("exit status 1")
		}
		return []byte("https://github.com/o/r/pull/7\n"), nil
	}
	t.Cleanup(func() { trustPRCommand = previous })
	return fake
}

// prProject is an evidence project on branch feat, pushed to a local remote.
func prProject(t *testing.T) string {
	t.Helper()
	root := evidenceProject(t)
	gitRun(t, root, "branch", "-M", "main")
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitRun(t, root, "init", "-q", "--bare", remote)
	gitRun(t, root, "remote", "add", "origin", remote)
	gitRun(t, root, "push", "-q", "origin", "main")
	gitRun(t, root, "checkout", "-q", "-b", "feat")
	writeProjectFile(t, root, "app/items.yaml", "base_url: http://y\nsteps: []\n")
	commitAll(t, root, "feat: return the requested item")
	gitRun(t, root, "push", "-q", "-u", "origin", "feat")
	return root
}

func runPR(t *testing.T, root string, extra ...string) (string, error) {
	t.Helper()
	return runTrustCapture(append([]string{"pr", "--cwd", root, "--feature", "ci", "--spec", "odd/tasks/items.md", "--risk", "Risk: none"}, extra...)...)
}

func TestRunTrustPROpensThePullRequestWithTheEvidenceAsItsBody(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	gh := useFakeGH(t)

	out, err := runPR(t, root)
	if err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	if len(gh.calls) != 1 {
		t.Fatalf("gh calls = %q, want one", gh.calls)
	}
	call := strings.Join(gh.calls[0], " ")
	if !strings.HasPrefix(call, "gh pr create --base main --head feat --title feat: return the requested item --body-file ") {
		t.Fatalf("gh call = %q", call)
	}
	if !strings.Contains(gh.body, "# Evidence: ci") || !strings.Contains(gh.body, "- [x] S1 — proven by items (http)") {
		t.Fatalf("PR body = %s, want the evidence package", gh.body)
	}
	if !strings.Contains(out, "https://github.com/o/r/pull/7") || !strings.Contains(out, "merging stays with you") {
		t.Fatalf("output = %s", out)
	}
	for _, c := range gh.calls {
		if strings.Contains(strings.Join(c, " "), "merge") {
			t.Fatalf("trust pr must never merge: %q", c)
		}
	}
}

func TestRunTrustPRUsesTheGivenBaseAndTitle(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	gh := useFakeGH(t)

	if out, err := runPR(t, root, "--base", "develop", "--title", "Items by id"); err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	if call := strings.Join(gh.calls[0], " "); !strings.HasPrefix(call, "gh pr create --base develop --head feat --title Items by id --body-file ") {
		t.Fatalf("gh call = %q", call)
	}
}

func TestRunTrustPRDoesNotOpenAPullRequestWithIncompleteEvidence(t *testing.T) {
	root := prProject(t)
	gh := useFakeGH(t)

	out, err := runPR(t, root)

	if err == nil || !strings.Contains(out, "missing: a trust run of feature ci") || len(gh.calls) != 0 {
		t.Fatalf("err = %v, gh calls %q, output %s", err, gh.calls, out)
	}
}

func TestRunTrustPRNeedsTheBranchPushed(t *testing.T) {
	root := prProject(t)
	writeProjectFile(t, root, "app/items.yaml", "base_url: http://z\nsteps: []\n")
	commitAll(t, root, "not pushed yet")
	passingRun(t, root)
	gh := useFakeGH(t)

	_, err := runPR(t, root)
	if err == nil || !strings.Contains(err.Error(), "feat has commits that are not pushed") || !strings.Contains(err.Error(), "git push") || len(gh.calls) != 0 {
		t.Fatalf("ahead: err = %v, gh calls %q", err, gh.calls)
	}

	gitRun(t, root, "checkout", "-q", "-b", "local-only")
	passingRun(t, root)
	_, err = runPR(t, root)
	if err == nil || !strings.Contains(err.Error(), "git push -u origin local-only") || len(gh.calls) != 0 {
		t.Fatalf("no upstream: err = %v, gh calls %q", err, gh.calls)
	}
}

func TestRunTrustPRRefusesTheBaseBranchAndReportsGHFailures(t *testing.T) {
	root := prProject(t)
	passingRun(t, root)
	gh := useFakeGH(t)

	if _, err := runPR(t, root, "--base", "feat"); err == nil || !strings.Contains(err.Error(), "is the base branch") || len(gh.calls) != 0 {
		t.Fatalf("base branch: err = %v, gh calls %q", err, gh.calls)
	}

	gh.fail = true
	_, err := runPR(t, root)
	if err == nil || !strings.Contains(err.Error(), "gh pr create failed") || !strings.Contains(err.Error(), "gh: not logged in") || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("gh failure: err = %v", err)
	}
}

func TestRunTrustPRRefusesABranchBehindItsUpstream(t *testing.T) {
	root := prProject(t)
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, root, "clone", "-q", "--branch", "feat", gitRun(t, root, "remote", "get-url", "origin"), other)
	writeProjectFile(t, other, "app/items.yaml", "base_url: http://other\nsteps: []\n")
	commitAll(t, other, "pushed from another clone")
	gitRun(t, other, "push", "-q", "origin", "feat")
	gitRun(t, root, "fetch", "-q", "origin")
	passingRun(t, root)
	gh := useFakeGH(t)

	_, err := runPR(t, root)

	if err == nil || !strings.Contains(err.Error(), "origin/feat has commits that feat does not") || !strings.Contains(err.Error(), "git pull --rebase") || len(gh.calls) != 0 {
		t.Fatalf("err = %v, gh calls %q", err, gh.calls)
	}
}

func TestRunTrustPRNamesTheRemoteBranchAsTheHead(t *testing.T) {
	root := prProject(t)
	gitRun(t, root, "push", "-q", "-u", "origin", "feat:feature/items")
	passingRun(t, root)
	gh := useFakeGH(t)

	if out, err := runPR(t, root); err != nil {
		t.Fatalf("err = %v, output %s", err, out)
	}
	if call := strings.Join(gh.calls[0], " "); !strings.Contains(call, "--head feature/items ") {
		t.Fatalf("gh call = %q, want the pushed branch name as --head", call)
	}
}
