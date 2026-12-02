package plan

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/primandproper/docent/internal/tour"
)

type (
	// Reader reads a file of the code a plan is laid over. A file that
	// doesn't exist is an answer (exists false), not an error.
	Reader func(ctx context.Context, path string) (content []byte, exists bool, err error)

	// Layer is one change's patch, ready to apply.
	Layer struct {
		_      struct{}
		Change string
		Files  []FilePatch
	}

	// File is one file as a change leaves it.
	File struct {
		_ struct{}
		// From is the path the change renamed the file from, or "".
		From string
		// Before and After are the file's lines before and after the change.
		// For a file only earlier changes touched, they are the same.
		Before []string
		After  []string
		// Segments are the change's own edits. Empty when only earlier
		// changes touched the file.
		Segments     []Segment
		BeforeExists bool
		AfterExists  bool
	}

	// State is every file a change and the changes under it touch, by path,
	// as that change leaves them.
	State struct {
		_     struct{}
		Files map[string]*File
	}

	entry struct {
		_      struct{}
		lines  []string
		exists bool
	}
)

// ErrCycle is returned when changes depend on each other in a loop.
var ErrCycle = errors.New("changes depend on each other in a loop")

// Order lists the changes a change is laid over, earliest first, ending with
// the change itself. Only changes in the same repo are listed: a change in
// another repo orders the work, but its patch touches other files. A
// dependency the tour doesn't define is skipped, for validation to report.
func Order(changes []tour.Change, name string) ([]string, error) {
	byName := map[string]*tour.Change{}
	for i := range changes {
		byName[changes[i].Name] = &changes[i]
	}

	target, ok := byName[name]
	if !ok {
		return nil, nil
	}

	var (
		out   []string
		visit func(c *tour.Change) error
	)

	// 1 while a change's dependencies are being walked, 2 once they have been.
	state := map[string]int{}

	visit = func(c *tour.Change) error {
		switch state[c.Name] {
		case 1:
			return fmt.Errorf("%w: %s", ErrCycle, c.Name)
		case 2:
			return nil
		}

		state[c.Name] = 1

		for _, dep := range c.DependsOn {
			if next, known := byName[dep]; known {
				if err := visit(next); err != nil {
					return err
				}
			}
		}

		state[c.Name] = 2

		if c.Repo == target.Repo {
			out = append(out, c.Name)
		}

		return nil
	}

	if err := visit(target); err != nil {
		return nil, err
	}

	return out, nil
}

// Under reports whether change a is laid over change b: whether b is among
// the changes a depends on, directly or not.
func Under(changes []tour.Change, a, b string) bool {
	order, err := Order(changes, a)

	return err == nil && a != b && slices.Contains(order, b)
}

// Build applies layers in order and returns the files as the last one leaves
// them. A patch that doesn't apply returns a *ConflictError.
func Build(ctx context.Context, layers []Layer, read Reader) (*State, error) {
	overlay := map[string]*entry{}

	load := func(path string) (*entry, error) {
		if e, ok := overlay[path]; ok {
			return e, nil
		}

		content, exists, err := read(ctx, path)
		if err != nil {
			return nil, err
		}

		return &entry{lines: Lines(content), exists: exists}, nil
	}

	state := &State{Files: map[string]*File{}}

	for i := range layers {
		layer := &layers[i]
		last := i == len(layers)-1

		for j := range layer.Files {
			patch := &layer.Files[j]

			file, err := applyFile(patch, load)
			if err != nil {
				var conflict *ConflictError
				if errors.As(err, &conflict) {
					conflict.Change = layer.Change
				}

				return nil, fmt.Errorf("change %s: %w", layer.Change, err)
			}

			if patch.Old != "" && patch.Old != patch.New {
				overlay[patch.Old] = &entry{}
			}

			if patch.New != "" {
				overlay[patch.New] = &entry{lines: file.After, exists: true}
			}

			if !last {
				continue
			}

			// A rename is shown at its new path; a deletion at its old one.
			at := patch.New
			if at == "" {
				at = patch.Old
			}

			state.Files[at] = file
		}
	}

	// What earlier changes left behind, for a step that points at it.
	for path, e := range overlay {
		if _, own := state.Files[path]; !own {
			state.Files[path] = &File{Before: e.lines, After: e.lines, BeforeExists: e.exists, AfterExists: e.exists}
		}
	}

	return state, nil
}

func applyFile(patch *FilePatch, load func(string) (*entry, error)) (*File, error) {
	file := &File{AfterExists: patch.New != ""}

	if patch.Old == "" {
		existing, err := load(patch.New)
		if err != nil {
			return nil, err
		}

		if existing.exists {
			return nil, &ConflictError{File: patch.New, Reason: "the patch creates this file, but it already exists"}
		}
	} else {
		before, err := load(patch.Old)
		if err != nil {
			return nil, err
		}

		if !before.exists {
			return nil, &ConflictError{File: patch.Old, Reason: "the patch changes this file, but it doesn't exist"}
		}

		file.Before, file.BeforeExists = before.lines, true

		if patch.New != "" && patch.New != patch.Old {
			file.From = patch.Old
		}
	}

	path := patch.New
	if path == "" {
		path = patch.Old
	}

	after, segments, err := Apply(path, file.Before, patch.Hunks)
	if err != nil {
		return nil, err
	}

	file.Segments = segments

	if file.AfterExists {
		file.After = after
	} else if len(after) > 0 {
		return nil, &ConflictError{File: path, Reason: "the patch deletes this file, but doesn't remove all of its lines"}
	}

	return file, nil
}
