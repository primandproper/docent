package plan

import (
	"fmt"
	"strings"
)

type (
	// Segment is one run of changed lines: what was there, and what replaces
	// it. Before and After are 0-based indexes into the file before and after
	// the patch, where the run starts.
	Segment struct {
		_       struct{}
		Removed []string
		Added   []string
		Before  int
		After   int
	}
)

// Lines splits file content into lines, without their terminators.
func Lines(content []byte) []string {
	if len(content) == 0 {
		return nil
	}

	lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}

	return lines
}

// Text joins lines back into file content.
func Text(lines []string) []byte {
	if len(lines) == 0 {
		return []byte{}
	}

	return []byte(strings.Join(lines, "\n") + "\n")
}

// Apply applies one file's hunks to its lines, strictly: every context line
// and every removed line must be in the file exactly as the patch has it. A
// hunk may sit at a different line than it says, since code above it may have
// moved it; the nearest place it fits is used. Nothing is merged or guessed.
func Apply(file string, before []string, hunks []Hunk) (after []string, segments []Segment, err error) {
	after = make([]string, 0, len(before))
	// consumed is how much of before has been copied or replaced so far.
	consumed := 0
	// shift is how far the last hunk sat from where it said it would.
	shift := 0

	for h := range hunks {
		hunk := &hunks[h]
		old := oldLines(hunk)

		want := hunk.OldStart - 1 + shift
		// A hunk that only adds lines to an empty file says it starts at 0.
		if hunk.OldStart == 0 {
			want = shift
		}

		at, found := find(before, old, max(want, consumed), consumed)
		if !found {
			return nil, nil, &ConflictError{File: file, Reason: mismatch(before, old, want, hunk.OldStart)}
		}

		shift = at - (hunk.OldStart - 1)
		if hunk.OldStart == 0 {
			shift = at
		}

		after = append(after, before[consumed:at]...)
		consumed = at

		var open *Segment

		for i := range hunk.Lines {
			line := &hunk.Lines[i]

			if line.Op == OpContext {
				open = nil
				after = append(after, before[consumed])
				consumed++

				continue
			}

			if open == nil {
				segments = append(segments, Segment{Before: consumed, After: len(after)})
				open = &segments[len(segments)-1]
			}

			if line.Op == OpRemove {
				open.Removed = append(open.Removed, before[consumed])
				consumed++
			} else {
				open.Added = append(open.Added, line.Text)
				after = append(after, line.Text)
			}
		}
	}

	return append(after, before[consumed:]...), segments, nil
}

// oldLines is what a hunk expects to find: its context and removed lines.
func oldLines(hunk *Hunk) []string {
	old := make([]string, 0, len(hunk.Lines))

	for i := range hunk.Lines {
		if hunk.Lines[i].Op != OpAdd {
			old = append(old, hunk.Lines[i].Text)
		}
	}

	return old
}

// find looks for old in lines, at want or as near to it as it fits, and never
// before floor.
func find(lines, old []string, want, floor int) (int, bool) {
	last := len(lines) - len(old)
	if last < floor {
		return 0, false
	}

	want = min(max(want, floor), last)

	// A hunk with nothing to match can only go where it says.
	if len(old) == 0 {
		return want, true
	}

	for distance := 0; want-distance >= floor || want+distance <= last; distance++ {
		if at := want + distance; at <= last && matches(lines, old, at) {
			return at, true
		}

		if at := want - distance; distance > 0 && at >= floor && matches(lines, old, at) {
			return at, true
		}
	}

	return 0, false
}

func matches(lines, old []string, at int) bool {
	for i := range old {
		if lines[at+i] != strings.TrimSuffix(old[i], "\r") {
			return false
		}
	}

	return true
}

// mismatch says where a hunk stopped fitting, for the place it was meant for.
func mismatch(lines, old []string, want, stated int) string {
	for i := range old {
		if at := want + i; at < 0 || at >= len(lines) || lines[at] != old[i] {
			return fmt.Sprintf("line %d isn't what the patch expects (%q)", max(stated, 1)+i, strings.TrimSpace(old[i]))
		}
	}

	return fmt.Sprintf("the hunk at line %d doesn't fit anywhere in the file", stated)
}
