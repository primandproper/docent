package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/primandproper/docent/internal/diag"
	"github.com/primandproper/docent/internal/gitsrc/gittest"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

const (
	workerSubscribe = "package worker\n\nfunc subscribe() {\n\ton(handle)\n}\n\nfunc handle() {}\n"
	workerBackoff   = "package worker\n\nfunc subscribe() {\n\ton(withBackoff(handle))\n}\n\nfunc handle() {}\n"
)

// planWorkspace is a tours folder beside a real `worker` repository, holding
// a plan of two changes to it, the second laid over the first. The patches
// are what `git diff` printed on a branch that is then thrown away.
func planWorkspace(t *testing.T) (repo *gittest.Repo, tourPath string) {
	t.Helper()

	top, err := filepath.EvalSymlinks(t.TempDir())
	must.NoError(t, err)

	must.NoError(t, os.MkdirAll(filepath.Join(top, "worker"), 0o750))
	repo = gittest.At(t, filepath.Join(top, "worker"))
	base := repo.Commit("add worker", map[string]string{"worker.go": workerV1})

	repo.Git("checkout", "-q", "-b", "scratch")

	first := repo.Commit("subscribe", map[string]string{"worker.go": workerSubscribe, "backoff.go": "package worker\n\nfunc withBackoff(f func()) func() { return f }\n"})
	second := repo.Commit("backoff", map[string]string{"worker.go": workerBackoff})
	subscribe := repo.Git("diff", base, first) + "\n"
	backoff := repo.Git("diff", first, second) + "\n"

	repo.Git("checkout", "-q", "main")
	repo.Git("branch", "-q", "-D", "scratch")

	tours := filepath.Join(top, "tours", ".tours")
	tourPath = filepath.Join(tours, "events.tour")

	must.NoError(t, os.MkdirAll(filepath.Join(tours, "events"), 0o750))
	must.NoError(t, os.WriteFile(filepath.Join(tours, "events", "subscribe.patch"), []byte(subscribe), 0o600))
	must.NoError(t, os.WriteFile(filepath.Join(tours, "events", "backoff.patch"), []byte(backoff), 0o600))
	must.NoError(t, os.WriteFile(tourPath, []byte(`{
  "docent": 1, "title": "Move the worker to events", "kind": "plan",
  "repos": {"worker": {"remote": "git@github.com:acme/worker.git", "ref": "main", "stamp": "`+base+`"}},
  "changes": {
    "subscribe": {"repo": "worker", "title": "Subscribe instead of polling", "patch": "events/subscribe.patch"},
    "backoff": {"repo": "worker", "title": "Back off on failure", "patch": "events/backoff.patch", "dependsOn": ["subscribe"]}
  },
  "steps": [
    {"id": "was", "description": "d", "change": "subscribe", "side": "before", "file": "worker.go", "pattern": "^func pollWorker"},
    {"id": "subscribe", "description": "d", "change": "subscribe", "file": "worker.go", "pattern": "^func subscribe"},
    {"id": "backoff", "description": "d", "change": "backoff", "file": "worker.go", "pattern": "withBackoff"},
    {"id": "helper", "description": "d", "change": "backoff", "file": "backoff.go", "pattern": "^func withBackoff"}
  ]
}`), 0o600))

	return repo, tourPath
}

func TestPlan(T *testing.T) {
	T.Parallel()

	T.Run("a plan whose patches apply validates clean", func(t *testing.T) {
		t.Parallel()

		_, tourPath := planWorkspace(t)

		code, stdout, stderr := run(t, "validate", tourPath)
		test.Eq(t, ExitClean, code, test.Sprint(stdout))
		test.Eq(t, "0 errors, 0 warnings in 1 tour\n", stdout)
		test.Eq(t, "", stderr)
	})

	T.Run("resolve prints the code a change proposes", func(t *testing.T) {
		t.Parallel()

		_, tourPath := planWorkspace(t)

		code, stdout, _ := run(t, "resolve", tourPath, "--step", "backoff")
		must.Eq(t, ExitClean, code)
		test.StrContains(t, stdout, "planned: after change backoff, applied to the tip")
		test.StrContains(t, stdout, "> 4 | \ton(withBackoff(handle))")

		code, stdout, _ = run(t, "resolve", tourPath, "--step", "was")
		must.Eq(t, ExitClean, code)
		test.StrContains(t, stdout, "planned: before change subscribe")
		test.StrContains(t, stdout, "> 3 | func pollWorker() {")

		code, stdout, _ = run(t, "resolve", tourPath, "--json")
		must.Eq(t, ExitClean, code)

		var steps []resolvedStep
		must.NoError(t, json.Unmarshal([]byte(stdout), &steps))
		must.Len(t, 4, steps)
		test.Eq(t, "worker", steps[3].Repo)
		test.Eq(t, "backoff", steps[3].Change)
		test.Eq(t, "after", steps[3].Side)
		test.Eq(t, "tip", steps[3].Base)
	})

	T.Run("a plan the code has moved under is stale, and can't be stamped", func(t *testing.T) {
		t.Parallel()

		repo, tourPath := planWorkspace(t)
		repo.Commit("rename the poller", map[string]string{"worker.go": "package worker\n\nfunc pollOnce() {\n\tpoll()\n}\n\nfunc handle() {}\n"})

		code, stdout, _ := run(t, "validate", tourPath, "--json")
		test.Eq(t, ExitClean, code)

		var report struct {
			Diagnostics []diag.Diagnostic `json:"diagnostics"`
		}

		must.NoError(t, json.Unmarshal([]byte(stdout), &report))
		must.Len(t, 1, report.Diagnostics, must.Sprint(stdout))
		test.Eq(t, diag.CodePlanStale, report.Diagnostics[0].Code)
		test.Eq(t, "/changes/subscribe/patch", report.Diagnostics[0].Pointer)
		test.Eq(t, diag.SeverityWarning, report.Diagnostics[0].Severity)

		code, stdout, _ = run(t, "stale", tourPath)
		test.Eq(t, ExitClean, code)
		test.StrContains(t, stdout, `the code under change "subscribe" has moved since the plan was written`)

		before := stampOf(t, tourPath)
		code, _, stderr := run(t, "stamp", tourPath)
		test.Eq(t, ExitErrors, code)
		test.StrContains(t, stderr, "plan-stale")
		test.Eq(t, before, stampOf(t, tourPath))
	})

	T.Run("a patch that applies nowhere is an error", func(t *testing.T) {
		t.Parallel()

		_, tourPath := planWorkspace(t)
		patch := filepath.Join(filepath.Dir(tourPath), "events", "subscribe.patch")
		must.NoError(t, os.WriteFile(patch, []byte("--- a/worker.go\n+++ b/worker.go\n@@ -3 +3 @@\n-func neverThere() {\n+func subscribe() {\n"), 0o600))

		code, stdout, _ := run(t, "validate", tourPath)
		test.Eq(t, ExitErrors, code)
		test.StrContains(t, stdout, "error   plan-patch-conflict  /changes/subscribe/patch")
		test.StrContains(t, stdout, "line 3 isn't what the patch expects")
	})

	T.Run("stamping a plan that applies moves its stamp", func(t *testing.T) {
		t.Parallel()

		repo, tourPath := planWorkspace(t)
		tip := repo.Commit("unrelated", map[string]string{"README.md": "# worker\n"})

		code, _, stderr := run(t, "stamp", tourPath, "--hashes")
		must.Eq(t, ExitClean, code, must.Sprint(stderr))
		test.Eq(t, tip, stampOf(t, tourPath))

		// Planned code is in no commit, so it gets no hash.
		steps, ok := readTour(t, tourPath)["steps"].([]any)
		must.True(t, ok)

		for _, step := range steps {
			fields, isObject := step.(map[string]any)
			must.True(t, isObject)
			test.MapNotContainsKey(t, fields, "contentHash")
		}

		code, stdout, _ := run(t, "validate", tourPath)
		test.Eq(t, ExitClean, code, test.Sprint(stdout))
	})
}
