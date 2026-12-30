// Package stamp records what code a tour is correct against: the commits, with
// Apply, or each anchor's own lines and hash, with RefreshAnchors.
package stamp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/primandproper/docent/internal/anchor"
	"github.com/primandproper/docent/internal/diag"
	"github.com/primandproper/docent/internal/tour"
	"github.com/primandproper/docent/internal/walk"
)

// ErrPlainTour is returned for a CodeTour file, which has nowhere to keep a stamp.
var ErrPlainTour = errors.New("a plain CodeTour file can't be stamped: stamps need \"docent\": 1 and `repos`")

type (
	// Options say what Apply records besides the stamps.
	Options struct {
		_ struct{}
		// Hashes also records each anchor's contentHash at the new stamp.
		Hashes bool
		// Force stamps even though anchors have drifted.
		Force bool
	}

	// Refresh is one anchor RefreshAnchors updated.
	Refresh struct {
		_    struct{}
		Step string
		// Label is the extra anchor's, or "" for the step's own.
		Label string
		// Moved is how many lines the anchor was shifted.
		Moved int
		// Changed is set when the code itself differs from what was recorded.
		Changed bool
	}

	// Move is one repo's stamp before and after.
	Move struct {
		_    struct{}
		Name string
		From string
		To   string
	}

	// Result is what Apply changed.
	Result struct {
		_     struct{}
		Moves []Move
	}

	// DriftError is returned when anchors don't resolve cleanly, which a new
	// stamp would hide.
	DriftError struct {
		_ struct{}
		// Anchors names each one, as "status  step" lines.
		Anchors []string
	}
)

func (e *DriftError) Error() string {
	return fmt.Sprintf("%d of this tour's anchors don't resolve cleanly, and stamping now would hide that:\n%s",
		len(e.Anchors), strings.Join(e.Anchors, "\n"))
}

// StatusOf is a resolved step's anchor status, counting a step that couldn't
// be resolved at all as missing.
func StatusOf(step *walk.Step) anchor.Status {
	switch {
	case planBroken(step) != "":
		return planBroken(step)
	case step.Anchor != nil:
		return step.Anchor.Location.Status
	case step.Problem != "":
		return anchor.StatusMissing
	default:
		return anchor.StatusOK
	}
}

// planBroken says how far a step's change is from applying to the code at
// the ref, when it doesn't: a new stamp there would leave its patch with
// nothing to apply to.
func planBroken(step *walk.Step) anchor.Status {
	if step.Plan == nil {
		return ""
	}

	switch step.Plan.Problem {
	case diag.CodePlanStale:
		return anchor.StatusChanged
	case diag.CodePlanPatchConflict, diag.CodePlanPatchMissing, diag.CodePlanPatchInvalid, diag.CodePlanChangeUnknown:
		return anchor.StatusMissing
	default:
		return ""
	}
}

// Drifted lists the anchors of a tour that don't resolve cleanly.
func Drifted(t *tour.Tour, steps []*walk.Step) []string {
	var drifted []string

	for i := range steps {
		if status := StatusOf(steps[i]); status != anchor.StatusOK {
			drifted = append(drifted, fmt.Sprintf("  %-10s %s", status, t.StepLabel(i)))
		}

		for j := range steps[i].Extras {
			if status := StatusOf(steps[i].Extras[j].Code); status != anchor.StatusOK {
				drifted = append(drifted, fmt.Sprintf("  %-10s %s, anchor %q", status, t.StepLabel(i), steps[i].Extras[j].Label))
			}
		}
	}

	return drifted
}

// Apply moves each of a tour's stamps to the commit its ref resolves to now,
// in t.Raw. It writes nothing: the caller saves the document with tour.Write
// once Apply has succeeded.
func Apply(ctx context.Context, walker walk.Walker, t *tour.Tour, opts *Options) (*Result, error) {
	if !t.IsDocent() {
		return nil, ErrPlainTour
	}

	steps := make([]*walk.Step, len(t.Steps))

	for i := range t.Steps {
		step, err := walker.Step(ctx, t, i)
		if err != nil {
			return nil, fmt.Errorf("resolving step %s: %w", t.StepLabel(i), err)
		}

		steps[i] = step
	}

	drifted := Drifted(t, steps)

	// A change no step is about can be stale too.
	changes, err := walker.Changes(ctx, t)
	if err != nil {
		return nil, err
	}

	for i := range changes {
		for j := range changes[i].Problems {
			if code := changes[i].Problems[j].Code; code == diag.CodePlanStale || code == diag.CodePlanPatchConflict {
				drifted = append(drifted, fmt.Sprintf("  %-10s change %s", code, changes[i].Name))
			}
		}
	}

	if len(drifted) > 0 && !opts.Force {
		return nil, &DriftError{Anchors: drifted}
	}

	result := &Result{}

	for i := range t.Repos {
		repo := &t.Repos[i]

		state, repoErr := walker.Repo(ctx, t, repo.Name)
		if repoErr != nil {
			return nil, repoErr
		}

		switch {
		case !state.Found:
			return nil, fmt.Errorf("repo %q isn't checked out here, so it can't be stamped", repo.Name)
		case state.Ref == nil || state.Ref.Commit == "":
			return nil, fmt.Errorf("repo %q has no commit to stamp: give it a `ref`, and make sure %s is a git repository", repo.Name, state.Root)
		}

		result.Moves = append(result.Moves, Move{Name: repo.Name, From: repo.Stamp, To: state.Ref.Commit})
	}

	for i := range result.Moves {
		tour.SetStamp(t.Raw, result.Moves[i].Name, result.Moves[i].To)
	}

	for i := range t.Steps {
		// A hash describes the code at its stamp, so moving the stamp without
		// recomputing it leaves a hash that describes nothing: it is cleared.
		tour.SetHash(t.Raw, i, hashOf(steps[i], opts.Hashes))

		for j := range steps[i].Extras {
			tour.SetAnchorHash(t.Raw, i, j, hashOf(steps[i].Extras[j].Code, opts.Hashes))
		}
	}

	return result, nil
}

// RefreshAnchors records the line and contentHash of each of a tour's anchors
// from the code the walker reads, in t.Raw, and leaves the stamps alone. It is
// how a change brings a tour up to date with itself: the commit it will land
// as doesn't exist yet, so there is nothing to stamp. Like Apply it writes
// nothing.
//
// Moved and changed anchors are what it is for. It refuses one that is
// missing or ambiguous, since there is no code to record.
func RefreshAnchors(ctx context.Context, walker walk.Walker, t *tour.Tour) ([]Refresh, error) {
	if !t.IsDocent() {
		return nil, ErrPlainTour
	}

	steps := make([]*walk.Step, len(t.Steps))

	var unresolved []string

	note := func(status anchor.Status, label string) {
		if status == anchor.StatusMissing || status == anchor.StatusAmbiguous {
			unresolved = append(unresolved, fmt.Sprintf("  %-10s %s", status, label))
		}
	}

	for i := range t.Steps {
		step, err := walker.Step(ctx, t, i)
		if err != nil {
			return nil, fmt.Errorf("resolving step %s: %w", t.StepLabel(i), err)
		}

		steps[i] = step
		note(StatusOf(step), t.StepLabel(i))

		for j := range step.Extras {
			note(StatusOf(step.Extras[j].Code), fmt.Sprintf("%s, anchor %q", t.StepLabel(i), step.Extras[j].Label))
		}
	}

	if len(unresolved) > 0 {
		return nil, &DriftError{Anchors: unresolved}
	}

	var out []Refresh

	record := func(step *walk.Step, label, extra string) (hash string, by int) {
		if step.Anchor == nil || (step.Plan != nil && step.Plan.Side != "") {
			return "", 0
		}

		loc := &step.Anchor.Location
		if loc.Status != anchor.StatusOK {
			out = append(out, Refresh{Step: label, Label: extra, Moved: loc.Offset, Changed: loc.Status == anchor.StatusChanged})
		}

		return hashOf(step, true), loc.Offset
	}

	for i, step := range steps {
		hash, by := record(step, t.StepLabel(i), "")
		tour.SetHash(t.Raw, i, hash)
		tour.ShiftStep(t.Raw, i, by)

		for j := range step.Extras {
			hash, by = record(step.Extras[j].Code, t.StepLabel(i), step.Extras[j].Label)
			tour.SetAnchorHash(t.Raw, i, j, hash)
			tour.ShiftAnchor(t.Raw, i, j, by)
		}
	}

	return out, nil
}

// RefreshAnchors records the line and contentHash of each of a tour's anchors
// from the code the walker reads, in t.Raw, and leaves the stamps alone. It is
// how a change brings a tour up to date with itself: the commit it will land
// as doesn't exist yet, so there is nothing to stamp. Like Apply it writes
// nothing.
//
// Moved and changed anchors are what it is for. It refuses one that is
// missing or ambiguous, since there is no code to record.
func RefreshAnchors(ctx context.Context, walker walk.Walker, t *tour.Tour) ([]Refresh, error) {
	if !t.IsDocent() {
		return nil, ErrPlainTour
	}

	steps := make([]*walk.Step, len(t.Steps))

	var unresolved []string

	note := func(status anchor.Status, label string) {
		if status == anchor.StatusMissing || status == anchor.StatusAmbiguous {
			unresolved = append(unresolved, fmt.Sprintf("  %-10s %s", status, label))
		}
	}

	for i := range t.Steps {
		step, err := walker.Step(ctx, t, i)
		if err != nil {
			return nil, fmt.Errorf("resolving step %s: %w", t.StepLabel(i), err)
		}

		steps[i] = step
		note(StatusOf(step), t.StepLabel(i))

		for j := range step.Extras {
			note(StatusOf(step.Extras[j].Code), fmt.Sprintf("%s, anchor %q", t.StepLabel(i), step.Extras[j].Label))
		}
	}

	if len(unresolved) > 0 {
		return nil, &DriftError{Anchors: unresolved}
	}

	var out []Refresh

	record := func(step *walk.Step, label, extra string) (hash string, by int) {
		if step.Anchor == nil || (step.Plan != nil && step.Plan.Side != "") {
			return "", 0
		}

		loc := &step.Anchor.Location
		if loc.Status != anchor.StatusOK {
			out = append(out, Refresh{Step: label, Label: extra, Moved: loc.Offset, Changed: loc.Status == anchor.StatusChanged})
		}

		return hashOf(step, true), loc.Offset
	}

	for i, step := range steps {
		hash, by := record(step, t.StepLabel(i), "")
		tour.SetHash(t.Raw, i, hash)
		tour.ShiftStep(t.Raw, i, by)

		for j := range step.Extras {
			hash, by = record(step.Extras[j].Code, t.StepLabel(i), step.Extras[j].Label)
			tour.SetAnchorHash(t.Raw, i, j, hash)
			tour.ShiftAnchor(t.Raw, i, j, by)
		}
	}

	return out, nil
}

func hashOf(step *walk.Step, hashes bool) string {
	// Planned code isn't in any commit, so there is nothing a hash could hold it to.
	if step.Plan != nil && step.Plan.Side != "" {
		return ""
	}

	if res := step.Anchor; hashes && res != nil && res.Content != nil {
		return anchor.Hash(anchor.SplitLines(res.Content), res.Location.Range)
	}

	return ""
}
