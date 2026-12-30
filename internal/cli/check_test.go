package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

func TestCheck(T *testing.T) {
	T.Parallel()

	const header = "// Package worker polls.\n// It has a header now.\n"

	T.Run("passes when the code only moved", func(t *testing.T) {
		t.Parallel()

		repo, tourPath := stampedWorkspace(t)

		code, _, _ := run(t, "stamp", "--hashes", tourPath)
		must.Eq(t, ExitClean, code)

		repo.Write(map[string]string{"worker.go": header + workerV1})

		code, stdout, _ := run(t, "check", tourPath)
		test.Eq(t, ExitClean, code, test.Sprint(stdout))
		test.StrContains(t, stdout, "0 errors, 0 warnings in 1 tour")
	})

	T.Run("fails on edited code until the tour is refreshed, and stays clean once squashed", func(t *testing.T) {
		t.Parallel()

		repo, tourPath := stampedWorkspace(t)

		code, _, _ := run(t, "stamp", "--hashes", tourPath)
		must.Eq(t, ExitClean, code)

		stamped := stampOf(t, tourPath)
		edited := header + strings.Replace(workerV1, "poll()", "pollTwice()", 1)
		repo.Write(map[string]string{"worker.go": edited})

		code, stdout, _ := run(t, "check", tourPath)
		test.Eq(t, ExitErrors, code)
		test.StrContains(t, stdout, "content-changed  step poll")
		test.StrContains(t, stdout, "docent stamp --working-tree")
		test.StrNotContains(t, stdout, "anchor-moved")

		code, stdout, stderr := run(t, "stamp", "--working-tree", tourPath)
		must.Eq(t, ExitClean, code, must.Sprint(stderr))
		test.StrContains(t, stdout, "changed  step poll (+2 lines)")
		test.StrContains(t, stdout, "moved    step handle (+2 lines)")
		test.Eq(t, stamped, stampOf(t, tourPath))

		code, stdout, _ = run(t, "check", tourPath)
		test.Eq(t, ExitClean, code, test.Sprint(stdout))

		// The stamp is now older than the code, but the hashes vouch for it.
		repo.Commit("squashed", map[string]string{"worker.go": edited})

		code, stdout, _ = run(t, "validate", "--strict", tourPath)
		test.Eq(t, ExitClean, code, test.Sprint(stdout))
	})

	T.Run("fails when the code is gone, which can't be refreshed away", func(t *testing.T) {
		t.Parallel()

		repo, tourPath := stampedWorkspace(t)
		repo.Write(map[string]string{"worker.go": "package worker\n\nfunc handle() {}\n"})

		code, stdout, _ := run(t, "check", tourPath)
		test.Eq(t, ExitErrors, code)
		test.StrContains(t, stdout, "pattern-no-match  step poll")

		before, err := os.ReadFile(tourPath)
		must.NoError(t, err)

		code, _, stderr := run(t, "stamp", "--working-tree", tourPath)
		test.Eq(t, ExitErrors, code)
		test.StrContains(t, stderr, "missing    poll")

		after, err := os.ReadFile(tourPath)
		must.NoError(t, err)
		test.Eq(t, string(before), string(after))
	})

	T.Run("a tour in a worktree is held to the worktree, not the checkout with the repo's name", func(t *testing.T) {
		t.Parallel()

		repo, outside := stampedWorkspace(t)
		repo.Git("remote", "add", "origin", "https://github.com/acme/worker.git")

		data, err := os.ReadFile(outside)
		must.NoError(t, err)
		repo.Commit("add tour", map[string]string{".tours/worker.tour": string(data)})

		code, _, _ := run(t, "stamp", "--hashes", filepath.Join(repo.Dir, ".tours", "worker.tour"))
		must.Eq(t, ExitClean, code)
		repo.Git("commit", "-qam", "stamp")

		worktree := filepath.Join(filepath.Dir(repo.Dir), "feature")
		repo.Git("worktree", "add", "-q", "-b", "feature", worktree)

		code, stdout, stderr := run(t, "check", worktree)
		must.Eq(t, ExitClean, code, must.Sprint(stdout, stderr))

		edited := strings.Replace(workerV1, "poll()", "pollTwice()", 1)
		must.NoError(t, os.WriteFile(filepath.Join(worktree, "worker.go"), []byte(edited), 0o600))

		code, stdout, _ = run(t, "check", worktree)
		test.Eq(t, ExitErrors, code)
		test.StrContains(t, stdout, "content-changed  step poll")

		code, _, _ = run(t, "check", repo.Dir)
		test.Eq(t, ExitClean, code)
	})

	T.Run("a refresh leaves a review in place", func(t *testing.T) {
		t.Parallel()

		repo, tourPath := stampedWorkspace(t)

		code, _, _ := run(t, "review", tourPath, "--name", "Jeffrey")
		must.Eq(t, ExitClean, code)

		repo.Write(map[string]string{"worker.go": header + workerV1})

		code, _, _ = run(t, "stamp", "--working-tree", tourPath)
		must.Eq(t, ExitClean, code)

		reviews, _ := readTour(t, tourPath)["reviewedBy"].([]any)
		test.Len(t, 1, reviews)
	})
}
