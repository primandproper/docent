package walk

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"

	"github.com/primandproper/docent/internal/anchor"
	"github.com/primandproper/docent/internal/diag"
	"github.com/primandproper/docent/internal/gitsrc"
	"github.com/primandproper/docent/internal/plan"
	"github.com/primandproper/docent/internal/tour"
)

// What a change's patch was applied to.
const (
	// BaseTip: the code at the repo's ref, as every other step reads it.
	BaseTip PlanBase = "tip"
	// BaseStamp: the code the plan was written against, because the patch no
	// longer applies to the code at the ref.
	BaseStamp PlanBase = "stamp"
)

// The sides of a change a step can show.
const (
	SideAfter  = "after"
	SideBefore = tour.SideBefore
)

// What a change does to a file.
const (
	FileAdded    = "added"
	FileModified = "modified"
	FileDeleted  = "deleted"
	FileRenamed  = "renamed"
)

type (
	// PlanBase is what a change's patch was applied to.
	PlanBase string

	// Plan is what a step of a plan shows of its change.
	Plan struct {
		_ struct{} `json:"-"`
		// Change and Title name the step's change.
		Change string `json:"change"`
		Title  string `json:"title"`
		// Landed is what the change went in with, once it has.
		Landed string `json:"landed"`
		// Base is what the patch was applied to, or "" when it couldn't be.
		Base PlanBase `json:"base"`
		// Problem and Detail say what is wrong with the change, if anything.
		Problem diag.Code `json:"problem"`
		Detail  string    `json:"detail"`
		// Side is which side of the change the step's code is: "after",
		// "before", or "" when the code is not planned code at all (the
		// step's file isn't one the change or those under it touch).
		Side string `json:"side"`
		// From is the path the change renames the file from, or "".
		From string `json:"from"`
		// Marks are the lines of the code shown that the change adds (on the
		// after side) or removes (on the before side).
		Marks []Span `json:"marks"`
		// Ghosts are the other side's lines: what the change removes, shown
		// among the code after it, or what it adds, among the code before.
		Ghosts []Ghost `json:"ghosts"`
		// Created and Deleted say the change makes or removes the whole file.
		Created bool `json:"created"`
		Deleted bool `json:"deleted"`
	}

	// Span is a run of lines, 1-based and inclusive.
	Span struct {
		_     struct{} `json:"-"`
		Start int      `json:"start"`
		End   int      `json:"end"`
	}

	// Ghost is a run of lines that aren't in the code shown, drawn just
	// above its line At. At is one past the last line to draw them at the end.
	Ghost struct {
		_     struct{} `json:"-"`
		Lines []string `json:"lines"`
		At    int      `json:"at"`
	}

	// ChangeState is where one change of a plan stands against the code.
	ChangeState struct {
		_      struct{} `json:"-"`
		Name   string   `json:"name"`
		Repo   string   `json:"repo"`
		Title  string   `json:"title"`
		Landed string   `json:"landed"`
		// Base is what the patch applied to, or "" when it didn't, or when
		// the repo isn't here to try.
		Base      PlanBase        `json:"base"`
		DependsOn []string        `json:"dependsOn"`
		Files     []ChangeFile    `json:"files"`
		Problems  []ChangeProblem `json:"problems"`
	}

	// ChangeFile is one file a change touches.
	ChangeFile struct {
		_    struct{} `json:"-"`
		Path string   `json:"path"`
		// Kind is added, modified, deleted or renamed.
		Kind string `json:"kind"`
	}

	// ChangeProblem is something wrong with a change.
	ChangeProblem struct {
		_      struct{}  `json:"-"`
		Code   diag.Code `json:"code"`
		Detail string    `json:"detail"`
		// Field is the field of the change at fault, or "" for all of it.
		Field string `json:"field"`
		// Index is the element of Field at fault, when it is a list.
		Index int `json:"index"`
	}

	// built is a change applied to the code.
	built struct {
		_ struct{}
		// state is nil when the patch couldn't be applied.
		state *plan.State
		// ref is what the patch was applied to.
		ref     *Ref
		base    PlanBase
		problem diag.Code
		detail  string
		// inherited is set when the problem is with a change under this one.
		inherited bool
	}
)

// patch reads and parses one change's patch, which lives beside the tour.
func (w *walker) patch(ctx context.Context, t *tour.Tour, c *tour.Change) (files []plan.FilePatch, problem diag.Code, detail string) {
	if c.Patch == "" {
		return nil, diag.CodePlanPatchMissing, fmt.Sprintf("change %q has no `patch`", c.Name)
	}

	content, err := w.source.ReadFile(ctx, filepath.Dir(t.Path), "", c.Patch)
	if err != nil {
		switch {
		case errors.Is(err, gitsrc.ErrEscapesRoot):
			return nil, diag.CodePathEscapesRoot, fmt.Sprintf("patch %q resolves outside the tour's folder and was not read", c.Patch)
		case errors.Is(err, gitsrc.ErrNotFound):
			return nil, diag.CodePlanPatchMissing, fmt.Sprintf("patch %q does not exist; paths are relative to the tour file", c.Patch)
		default:
			return nil, diag.CodePlanPatchMissing, fmt.Sprintf("patch %q could not be read: %v", c.Patch, err)
		}
	}

	files, err = plan.ParsePatch(content)
	if err != nil {
		return nil, diag.CodePlanPatchInvalid, fmt.Sprintf("patch %q: %v", c.Patch, err)
	}

	for i := range files {
		for _, p := range []string{files[i].Old, files[i].New} {
			if _, cleanErr := gitsrc.CleanRelative(p); p != "" && cleanErr != nil {
				return nil, diag.CodePathEscapesRoot, fmt.Sprintf("patch %q names %q, which is outside the repo", c.Patch, p)
			}
		}
	}

	return files, "", ""
}

// build applies a change, and the changes under it, to the code in root. It
// tries the code at tip first, the way every other step is read; if the patch
// no longer fits there it falls back to the commit the plan was written
// against, and says so.
func (w *walker) build(ctx context.Context, t *tour.Tour, c *tour.Change, repo *tour.Repo, root string, tip *Ref) (*built, error) {
	order, err := plan.Order(t.Changes, c.Name)
	if err != nil {
		// A loop is something wrong with the plan, not a failure to read it.
		//nolint:nilerr // reported as a problem with the change
		return &built{problem: diag.CodePlanDependencyCycle, detail: err.Error()}, nil
	}

	var all, pending []plan.Layer

	for _, name := range order {
		under := t.ChangeNamed(name)

		files, problem, detail := w.patch(ctx, t, under)
		if problem != "" {
			return &built{problem: problem, detail: detail, inherited: name != c.Name}, nil
		}

		layer := plan.Layer{Change: name, Files: files}
		all = append(all, layer)

		// A change that has landed is already in the code at the tip.
		if under.Landed == "" {
			pending = append(pending, layer)
		}
	}

	var conflict *plan.ConflictError

	// A landed change's patch only means anything against the code before it.
	if c.Landed == "" {
		state, attemptErr := plan.Build(ctx, pending, w.reader(root, tip.Commit))

		switch {
		case attemptErr == nil:
			return &built{state: state, ref: tip, base: BaseTip}, nil
		case !errors.As(attemptErr, &conflict):
			return nil, attemptErr
		}
	}

	if stamp := w.stampRef(ctx, root, repo); stamp != nil && stamp.Commit != tip.Commit {
		state, attemptErr := plan.Build(ctx, all, w.reader(root, stamp.Commit))

		var atStamp *plan.ConflictError

		switch {
		case attemptErr == nil && c.Landed != "":
			return &built{state: state, ref: stamp, base: BaseStamp}, nil
		case attemptErr == nil:
			return &built{
				state: state, ref: stamp, base: BaseStamp, problem: diag.CodePlanStale, inherited: conflict.Change != c.Name,
				detail: fmt.Sprintf("the code under change %q has moved since the plan was written (%s), so the change is shown against %s", c.Name, conflict.Error(), stamp.Name),
			}, nil
		case !errors.As(attemptErr, &atStamp):
			return nil, attemptErr
		}
	}

	if c.Landed != "" {
		// What it changed is in the code now; there is nothing left to lay over it.
		return &built{}, nil
	}

	detail := fmt.Sprintf("change %q doesn't apply: %s", c.Name, conflict.Error())
	if conflict.Change != c.Name {
		detail = fmt.Sprintf("change %q can't be applied, because %q, which it depends on, doesn't apply", c.Name, conflict.Change)
	}

	return &built{problem: diag.CodePlanPatchConflict, detail: detail, inherited: conflict.Change != c.Name}, nil
}

// stampRef resolves a repo's stamp, or returns nil when it has none here.
func (w *walker) stampRef(ctx context.Context, root string, repo *tour.Repo) *Ref {
	if repo == nil || repo.Stamp == "" || w.git == nil {
		return nil
	}

	sha, err := w.git.Commit(ctx, root, repo.Stamp)
	if err != nil {
		return nil
	}

	return &Ref{Requested: repo.Stamp, Kind: RefPinned, Name: sha[:min(len(sha), 7)], Commit: sha}
}

// reader reads the code a plan is laid over.
func (w *walker) reader(root, ref string) plan.Reader {
	return func(ctx context.Context, path string) ([]byte, bool, error) {
		content, err := w.source.ReadFile(ctx, root, ref, path)

		switch {
		case err == nil:
			return content, true, nil
		case errors.Is(err, gitsrc.ErrNotFound), errors.Is(err, gitsrc.ErrIsDirectory):
			return nil, false, nil
		case errors.Is(err, gitsrc.ErrEscapesRoot):
			return nil, false, &plan.ConflictError{File: path, Reason: "the path resolves outside the repo"}
		default:
			return nil, false, err
		}
	}
}

// planned resolves a file step against its change. It reports whether it
// did: when the change can't be applied, or doesn't touch the step's file,
// the step is resolved against the code as it is, like any other.
func (w *walker) planned(ctx context.Context, t *tour.Tour, s *tour.Step, repo *tour.Repo, out *Step) (bool, error) {
	c := t.ChangeNamed(s.Change)
	if c == nil {
		out.Plan = &Plan{
			Change: s.Change, Problem: diag.CodePlanChangeUnknown,
			Detail: fmt.Sprintf("change %q is not defined in the tour's `changes`", s.Change),
		}

		return false, nil
	}

	out.Plan = &Plan{Change: c.Name, Title: c.Title, Landed: c.Landed, Marks: []Span{}, Ghosts: []Ghost{}}

	// A change is made in one repo. Code in another is read as it is.
	if repo == nil || c.Repo != repo.Name {
		return false, nil
	}

	b, err := w.build(ctx, t, c, repo, out.Root, out.Ref)
	if err != nil {
		return false, err
	}

	out.Plan.Base, out.Plan.Problem, out.Plan.Detail = b.base, b.problem, b.detail

	if b.state == nil {
		return false, nil
	}

	// Everything on the step is read at what the patch applied to.
	out.Ref = b.ref

	clean, err := gitsrc.CleanRelative(s.File)
	if err != nil {
		return false, nil //nolint:nilerr // the ordinary path reports a path that escapes
	}

	file := b.state.Files[filepath.ToSlash(clean)]
	if file == nil {
		return false, nil
	}

	out.Anchor = show(s, file, out.Plan)

	return true, nil
}

// show lays one side of a planned file out for a step: its lines, where the
// step's anchor lands in them, and what the change does to them.
func show(s *tour.Step, file *plan.File, view *Plan) *anchor.Resolution {
	view.Side = SideAfter
	view.From = file.From
	view.Created = !file.BeforeExists && file.AfterExists
	view.Deleted = file.BeforeExists && !file.AfterExists

	// There is no "after" of a deleted file to show.
	if s.Side == tour.SideBefore || view.Deleted {
		view.Side = SideBefore
	}

	lines, exists := file.After, file.AfterExists
	if view.Side == SideBefore {
		lines, exists = file.Before, file.BeforeExists
	}

	if !exists {
		return &anchor.Resolution{File: s.File, Location: anchor.Location{
			Status: anchor.StatusMissing, Problem: diag.CodeFileMissing,
			Detail: fmt.Sprintf("%q does not exist before change %q, which creates it", s.File, view.Change),
		}}
	}

	for i := range file.Segments {
		seg := &file.Segments[i]

		own, other, at := seg.Added, seg.Removed, seg.After
		if view.Side == SideBefore {
			own, other, at = seg.Removed, seg.Added, seg.Before
		}

		if len(own) > 0 {
			view.Marks = append(view.Marks, Span{Start: at + 1, End: at + len(own)})
		}

		if len(other) > 0 {
			ghost := Ghost{At: at + 1, Lines: other}
			// What replaces removed lines reads best right after them.
			if view.Side == SideBefore {
				ghost.At += len(own)
			}

			view.Ghosts = append(view.Ghosts, ghost)
		}
	}

	return &anchor.Resolution{
		File:      s.File,
		Content:   plan.Text(lines),
		Location:  anchor.Locate(lines, anchor.Spec{Line: s.Line, Pattern: s.Pattern, Selection: s.Selection}),
		LineCount: len(lines),
	}
}

func (w *walker) Changes(ctx context.Context, t *tour.Tour) ([]ChangeState, error) {
	ctx, span := w.tracer.StartSpan(ctx)
	defer span.End()

	states := make([]ChangeState, 0, len(t.Changes))
	// touched is the paths each change's patch names, for spotting two
	// changes to one file that the plan doesn't order.
	touched := map[string][]string{}

	for i := range t.Changes {
		c := &t.Changes[i]
		state := ChangeState{
			Name: c.Name, Repo: c.Repo, Title: c.Title, Landed: c.Landed,
			DependsOn: append([]string{}, c.DependsOn...), Files: []ChangeFile{}, Problems: []ChangeProblem{},
		}

		for j, dep := range c.DependsOn {
			if t.ChangeNamed(dep) == nil {
				state.Problems = append(state.Problems, ChangeProblem{
					Code: diag.CodePlanDependencyUnknown, Field: "dependsOn", Index: j,
					Detail: fmt.Sprintf("change %q depends on %q, which the plan doesn't define", c.Name, dep),
				})
			}
		}

		if files, problem, detail := w.patch(ctx, t, c); problem != "" {
			state.Problems = append(state.Problems, ChangeProblem{Code: problem, Detail: detail, Field: "patch"})
		} else {
			state.Files, touched[c.Name] = changeFiles(files)
		}

		var repo *tour.Repo

		for j := range t.Repos {
			if t.Repos[j].Name == c.Repo {
				repo = &t.Repos[j]
			}
		}

		if repo == nil {
			state.Problems = append(state.Problems, ChangeProblem{
				Code: diag.CodeRepoUnknown, Field: "repo",
				Detail: fmt.Sprintf("change %q is in repo %q, which is not defined in the tour's `repos`", c.Name, c.Repo),
			})
			states = append(states, state)

			continue
		}

		if err := w.apply(ctx, t, c, repo, &state); err != nil {
			return nil, fmt.Errorf("applying change %q: %w", c.Name, err)
		}

		states = append(states, state)
	}

	for i := range t.Changes {
		for j := range i {
			a, b := &t.Changes[j], &t.Changes[i]
			if a.Repo != b.Repo || plan.Under(t.Changes, a.Name, b.Name) || plan.Under(t.Changes, b.Name, a.Name) {
				continue
			}

			for _, path := range touched[b.Name] {
				if !slices.Contains(touched[a.Name], path) {
					continue
				}

				states[i].Problems = append(states[i].Problems, ChangeProblem{
					Code:   diag.CodePlanOrderAmbiguous,
					Detail: fmt.Sprintf("changes %q and %q both change %s, and neither depends on the other", a.Name, b.Name, path),
				})

				break
			}
		}
	}

	return states, nil
}

// apply tries a change against the code and records how it went. A repo that
// isn't checked out is not the change's problem: its steps say so.
func (w *walker) apply(ctx context.Context, t *tour.Tour, c *tour.Change, repo *tour.Repo, state *ChangeState) error {
	if w.repos == nil {
		return nil
	}

	checkout, err := w.repos.Resolve(ctx, repo)
	if err != nil {
		return fmt.Errorf("resolving repo %q: %w", repo.Name, err)
	}

	if !checkout.Found {
		return nil
	}

	tip := w.resolveRef(ctx, checkout.Root, repo.Ref)
	if tip.Problem == diag.CodeRefMissing {
		return nil
	}

	b, err := w.build(ctx, t, c, repo, checkout.Root, tip)
	if err != nil {
		return err
	}

	state.Base = b.base

	// A problem with a change under this one is reported there, once.
	already := slices.ContainsFunc(state.Problems, func(p ChangeProblem) bool { return p.Code == b.problem })
	if b.problem != "" && !b.inherited && !already {
		state.Problems = append(state.Problems, ChangeProblem{Code: b.problem, Detail: b.detail, Field: "patch"})
	}

	return nil
}

// changeFiles lists what a patch does to each file, and every path it names.
func changeFiles(files []plan.FilePatch) (out []ChangeFile, paths []string) {
	out = make([]ChangeFile, 0, len(files))

	for i := range files {
		f := &files[i]

		switch {
		case f.Old == "":
			out = append(out, ChangeFile{Path: f.New, Kind: FileAdded})
		case f.New == "":
			out = append(out, ChangeFile{Path: f.Old, Kind: FileDeleted})
		case f.Old != f.New:
			out = append(out, ChangeFile{Path: f.New, Kind: FileRenamed})
		default:
			out = append(out, ChangeFile{Path: f.New, Kind: FileModified})
		}

		for _, p := range []string{f.Old, f.New} {
			if p != "" && !slices.Contains(paths, p) {
				paths = append(paths, p)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })

	return out, paths
}
