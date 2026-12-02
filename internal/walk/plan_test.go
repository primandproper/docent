package walk

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/primandproper/docent/internal/anchor"
	"github.com/primandproper/docent/internal/diag"
	"github.com/primandproper/docent/internal/gitsrc/gittest"
	"github.com/primandproper/docent/internal/tour"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

const (
	updateV1 = `package items

func Update(in Item) error {
	tx := begin()
	if err := tx.Save(in); err != nil {
		return err
	}
	return tx.Commit()
}
`
	updateEmit = `package items

func Update(in Item) error {
	tx := begin()
	if err := tx.Save(in); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return publish(in)
}
`
	updateRetry = `package items

func Update(in Item) error {
	tx := begin()
	if err := tx.Save(in); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return retry(func() error {
		return publish(in)
	})
}
`
)

// planned is a repo with a plan written against it: two changes to one file,
// the second laid over the first, as patches `git diff` made.
type planned struct {
	repo  *gittest.Repo
	tour  *tour.Tour
	base  string
	emit  string
	retry string
}

// newPlanned builds the repo and the plan. The changes are made on a scratch
// branch only to take their diffs: main never has them.
func newPlanned(t *testing.T) *planned {
	t.Helper()

	repo := gittest.New(t)
	base := repo.Commit("base", map[string]string{
		"items/update.go": updateV1,
		"items/poll.go":   "package items\n\nfunc poll() {}\n",
		"items/list.go":   "package items\n\nfunc List() {}\n",
	})

	repo.Git("checkout", "-q", "-b", "scratch")
	repo.Git("rm", "-q", "items/poll.go")

	first := repo.Commit("emit", map[string]string{
		"items/update.go":     updateEmit,
		"events/publisher.go": "package events\n\nfunc Publish() {}\n",
	})
	second := repo.Commit("retry", map[string]string{"items/update.go": updateRetry})
	emit := repo.Git("diff", base, first) + "\n"
	retry := repo.Git("diff", first, second) + "\n"

	repo.Git("checkout", "-q", "main")

	dir := t.TempDir()
	gittest.Attach(t, dir).Write(map[string]string{"plan/emit.patch": emit, "plan/retry.patch": retry})

	return &planned{
		repo: repo, base: base, emit: emit, retry: retry,
		tour: &tour.Tour{
			Path: filepath.Join(dir, "p.tour"), Root: dir, Format: 1, Kind: tour.KindPlan,
			Repos: []tour.Repo{{Name: "api", Ref: "main", Stamp: base}},
			Changes: []tour.Change{
				{Name: "emit", Repo: "api", Title: "Emit events", Patch: "plan/emit.patch"},
				{Name: "retry", Repo: "api", Title: "Retry", Patch: "plan/retry.patch", DependsOn: []string{"emit"}},
			},
		},
	}
}

func (p *planned) step(t *testing.T, s *tour.Step) *Step {
	t.Helper()

	p.tour.Steps = []tour.Step{*s}

	step, err := gitWalker(t, p.repo.Dir).Step(t.Context(), p.tour, 0)
	must.NoError(t, err)

	return step
}

func (p *planned) changes(t *testing.T) []ChangeState {
	t.Helper()

	changes, err := gitWalker(t, p.repo.Dir).Changes(t.Context(), p.tour)
	must.NoError(t, err)

	return changes
}

func TestWalker_Plan(T *testing.T) {
	T.Parallel()

	T.Run("a step reads its file as its change leaves it", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		step := p.step(t, &tour.Step{Change: "emit", File: "items/update.go", Pattern: `return publish\(in\)`})

		test.Eq(t, "api", step.Repo)
		test.Eq(t, updateEmit, string(step.Anchor.Content))
		test.Eq(t, anchor.StatusOK, step.Anchor.Location.Status)
		test.Eq(t, 11, step.Anchor.Location.Range.StartLine)
		test.Eq(t, BaseTip, step.Plan.Base)
		test.Eq(t, SideAfter, step.Plan.Side)
		test.Eq(t, "Emit events", step.Plan.Title)
		test.Eq(t, []Span{{Start: 8, End: 11}}, step.Plan.Marks)
		test.Eq(t, []Ghost{{At: 8, Lines: []string{"\treturn tx.Commit()"}}}, step.Plan.Ghosts)
		test.Eq(t, "", string(step.Plan.Problem))
	})

	T.Run("a later change is shown over the ones it depends on", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		step := p.step(t, &tour.Step{Change: "retry", File: "items/update.go", Pattern: `retry\(func`})

		test.Eq(t, updateRetry, string(step.Anchor.Content))
		// Only its own edit is marked: what emit added is plain code to it.
		test.Eq(t, []Span{{Start: 11, End: 13}}, step.Plan.Marks)
		test.Eq(t, []Ghost{{At: 11, Lines: []string{"\treturn publish(in)"}}}, step.Plan.Ghosts)
	})

	T.Run("a file an earlier change made is there for a later one", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		step := p.step(t, &tour.Step{Change: "retry", File: "events/publisher.go", Pattern: "^func Publish"})

		test.Eq(t, anchor.StatusOK, step.Anchor.Location.Status)
		test.Eq(t, SideAfter, step.Plan.Side)
		test.False(t, step.Plan.Created)
		test.Len(t, 0, step.Plan.Marks)
	})

	T.Run("a new file is all added, and a deleted one is shown as it was", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)

		created := p.step(t, &tour.Step{Change: "emit", File: "events/publisher.go", Line: 3})
		test.True(t, created.Plan.Created)
		test.Eq(t, []Span{{Start: 1, End: 3}}, created.Plan.Marks)
		test.Eq(t, anchor.StatusOK, created.Anchor.Location.Status)

		deleted := p.step(t, &tour.Step{Change: "emit", File: "items/poll.go", Pattern: "^func poll"})
		test.True(t, deleted.Plan.Deleted)
		test.Eq(t, SideBefore, deleted.Plan.Side)
		test.Eq(t, []Span{{Start: 1, End: 3}}, deleted.Plan.Marks)
		test.Eq(t, 3, deleted.Anchor.Location.Range.StartLine)
	})

	T.Run("the before side shows what a change removes", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		step := p.step(t, &tour.Step{Change: "emit", Side: tour.SideBefore, File: "items/update.go", Pattern: `return tx\.Commit\(\)`})

		test.Eq(t, updateV1, string(step.Anchor.Content))
		test.Eq(t, SideBefore, step.Plan.Side)
		test.Eq(t, []Span{{Start: 8, End: 8}}, step.Plan.Marks)
		must.Len(t, 1, step.Plan.Ghosts)
		test.Eq(t, 9, step.Plan.Ghosts[0].At)
		test.Len(t, 4, step.Plan.Ghosts[0].Lines)

		// A file the change creates has no before to show.
		missing := p.step(t, &tour.Step{Change: "emit", Side: tour.SideBefore, File: "events/publisher.go"})
		test.Eq(t, anchor.StatusMissing, missing.Anchor.Location.Status)
	})

	T.Run("a file the plan doesn't touch is read as it is", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		step := p.step(t, &tour.Step{Change: "emit", File: "items/list.go", Pattern: "^func List"})

		test.Eq(t, anchor.StatusOK, step.Anchor.Location.Status)
		test.Eq(t, "", step.Plan.Side)
		test.Eq(t, "emit", step.Plan.Change)
	})

	T.Run("code that moves elsewhere in the file doesn't make a plan stale", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		p.repo.Commit("a comment", map[string]string{"items/update.go": "// Package items.\n" + updateV1})

		step := p.step(t, &tour.Step{Change: "emit", File: "items/update.go", Pattern: `return publish\(in\)`})
		test.Eq(t, BaseTip, step.Plan.Base)
		test.Eq(t, 12, step.Anchor.Location.Range.StartLine)
		test.Eq(t, "", string(step.Plan.Problem))
	})

	T.Run("a change whose lines moved on is shown as written, and says so", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		p.repo.Commit("someone got there first", map[string]string{"items/update.go": "package items\n\nfunc Update() {}\n"})

		step := p.step(t, &tour.Step{Change: "emit", File: "items/update.go", Pattern: `return publish\(in\)`})
		test.Eq(t, BaseStamp, step.Plan.Base)
		test.Eq(t, diag.CodePlanStale, step.Plan.Problem)
		test.Eq(t, p.base, step.Ref.Commit)
		test.Eq(t, updateEmit, string(step.Anchor.Content))

		changes := p.changes(t)
		must.Len(t, 1, changes[0].Problems)
		test.Eq(t, diag.CodePlanStale, changes[0].Problems[0].Code)
		test.Eq(t, BaseStamp, changes[0].Base)
	})

	T.Run("a change that applies nowhere falls back to the code as it is", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		p.tour.Repos[0].Stamp = ""
		p.repo.Commit("someone got there first", map[string]string{"items/update.go": "package items\n\nfunc Update() {}\n"})

		step := p.step(t, &tour.Step{Change: "emit", File: "items/update.go"})
		test.Eq(t, diag.CodePlanPatchConflict, step.Plan.Problem)
		test.Eq(t, "", step.Plan.Side)
		test.StrContains(t, string(step.Anchor.Content), "func Update() {}")

		// The change over it is broken by it, and that is reported once.
		changes := p.changes(t)
		must.Len(t, 1, changes[0].Problems)
		test.Eq(t, diag.CodePlanPatchConflict, changes[0].Problems[0].Code)
		test.Len(t, 0, changes[1].Problems)
		test.Eq(t, PlanBase(""), changes[1].Base)
	})

	T.Run("a change that has landed is skipped under the ones still to come", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		p.repo.Git("rm", "-q", "items/poll.go")
		landed := p.repo.Commit("emit, for real", map[string]string{
			"items/update.go":     updateEmit,
			"events/publisher.go": "package events\n\nfunc Publish() {}\n",
		})
		p.tour.Changes[0].Landed = landed

		step := p.step(t, &tour.Step{Change: "retry", File: "items/update.go", Pattern: `retry\(func`})
		test.Eq(t, BaseTip, step.Plan.Base)
		test.Eq(t, updateRetry, string(step.Anchor.Content))

		// The landed change itself is still shown, against what it was written for.
		was := p.step(t, &tour.Step{Change: "emit", File: "items/update.go", Pattern: `return publish\(in\)`})
		test.Eq(t, BaseStamp, was.Plan.Base)
		test.Eq(t, landed, was.Plan.Landed)
		test.Eq(t, "", string(was.Plan.Problem))
		test.Len(t, 1, was.Plan.Marks)

		for _, change := range p.changes(t) {
			test.Len(t, 0, change.Problems)
		}
	})

	T.Run("a step can't name a change the plan doesn't have", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		step := p.step(t, &tour.Step{Repo: "api", Change: "nope", File: "items/update.go"})

		test.Eq(t, diag.CodePlanChangeUnknown, step.Plan.Problem)
		test.Eq(t, updateV1, string(step.Anchor.Content))
	})
}

func TestWalker_Changes(T *testing.T) {
	T.Parallel()

	T.Run("lists what each change touches", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		changes := p.changes(t)

		must.Len(t, 2, changes)
		test.Eq(t, []ChangeFile{
			{Path: "events/publisher.go", Kind: FileAdded},
			{Path: "items/poll.go", Kind: FileDeleted},
			{Path: "items/update.go", Kind: FileModified},
		}, changes[0].Files)
		test.Eq(t, BaseTip, changes[1].Base)
		test.Eq(t, []string{"emit"}, changes[1].DependsOn)
		test.Len(t, 0, changes[0].Problems)
		test.Len(t, 0, changes[1].Problems)
	})

	T.Run("two changes to one file must be ordered", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		p.tour.Changes[1].DependsOn = nil

		problems := p.changes(t)[1].Problems
		codes := make([]diag.Code, 0, len(problems))

		for i := range problems {
			codes = append(codes, problems[i].Code)
		}

		test.SliceContains(t, codes, diag.CodePlanOrderAmbiguous)
	})

	T.Run("reports a patch that is missing, unreadable or outside the folder", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		must.NoError(t, os.WriteFile(filepath.Join(p.tour.Root, "plan", "prose.patch"), []byte("please add retries\n"), 0o600))

		p.tour.Changes = []tour.Change{
			{Name: "gone", Repo: "api", Patch: "plan/nope.patch"},
			{Name: "prose", Repo: "api", Patch: "plan/prose.patch"},
			{Name: "outside", Repo: "api", Patch: "../../etc/passwd"},
			{Name: "elsewhere", Repo: "nope", Patch: "plan/emit.patch", DependsOn: []string{"missing"}},
		}

		changes := p.changes(t)
		test.Eq(t, diag.CodePlanPatchMissing, changes[0].Problems[0].Code)
		test.Eq(t, diag.CodePlanPatchInvalid, changes[1].Problems[0].Code)
		test.Eq(t, diag.CodePathEscapesRoot, changes[2].Problems[0].Code)
		test.Eq(t, diag.CodePlanDependencyUnknown, changes[3].Problems[0].Code)
		test.Eq(t, diag.CodeRepoUnknown, changes[3].Problems[1].Code)
	})

	T.Run("reports changes that depend on each other", func(t *testing.T) {
		t.Parallel()

		p := newPlanned(t)
		p.tour.Changes[0].DependsOn = []string{"retry"}

		changes := p.changes(t)
		test.Eq(t, diag.CodePlanDependencyCycle, changes[0].Problems[0].Code)
	})

	T.Run("a tour that isn't a plan has none", func(t *testing.T) {
		t.Parallel()

		tr, source := fixture()

		changes, err := NewWalker(&Dependencies{Source: source}).Changes(t.Context(), tr)
		must.NoError(t, err)
		test.Len(t, 0, changes)
	})
}
