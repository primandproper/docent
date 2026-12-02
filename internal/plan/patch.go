// Package plan works out what a plan tour proposes: it reads each change's
// patch and applies the patches, in dependency order, to the code as it is.
// Nothing is written anywhere: a planned file only ever exists in memory.
package plan

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const devNull = "/dev/null"

// The kinds of line in a hunk.
const (
	OpContext Op = ' '
	OpAdd     Op = '+'
	OpRemove  Op = '-'
)

type (
	// Op is what a line of a hunk does.
	Op byte

	// Line is one line of a hunk.
	Line struct {
		_    struct{}
		Text string
		Op   Op
	}

	// Hunk is one `@@` block of a patch.
	Hunk struct {
		_     struct{}
		Lines []Line
		// OldStart is the 1-based line the hunk says it starts at, before.
		OldStart int
	}

	// FilePatch is what a patch does to one file.
	FilePatch struct {
		_ struct{}
		// Old is the file's path before, or "" when the patch creates it.
		Old string
		// New is the file's path after, or "" when the patch deletes it.
		New   string
		Hunks []Hunk
	}

	// ConflictError says a patch doesn't apply to the code it was given.
	ConflictError struct {
		_ struct{}
		// Change is the change whose patch it is, when Build applied it.
		Change string
		File   string
		// Reason is a sentence fragment: "line 12 isn't what the patch expects".
		Reason string
	}
)

// ErrPatchInvalid is returned for a patch that can't be read.
var ErrPatchInvalid = errors.New("not a patch Docent can read")

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%s: %s", e.File, e.Reason)
}

func invalid(line int, format string, args ...any) error {
	return fmt.Errorf("%w: line %d: %s", ErrPatchInvalid, line, fmt.Sprintf(format, args...))
}

// ParsePatch reads a patch in git's unified format: what `git diff` prints.
// It understands new files, deletions and renames. It refuses binary patches
// and quoted paths.
func ParsePatch(data []byte) ([]FilePatch, error) {
	var (
		out     []FilePatch
		current *FilePatch
		// sawOld and sawNew say whether the current file's `---` and `+++`
		// lines have been read: the paths they give are the ones to trust.
		sawOld, sawNew bool
	)

	flush := func() {
		// A header with nothing under it (a mode change) changes no text.
		if current != nil && (len(current.Hunks) > 0 || current.Old != current.New) {
			out = append(out, *current)
		}

		current, sawOld, sawNew = nil, false, false
	}

	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()

			current = &FilePatch{}
			current.Old, current.New = gitHeaderPaths(line)
		case strings.HasPrefix(line, "GIT binary patch"), strings.HasPrefix(line, "Binary files "):
			return nil, invalid(i+1, "binary files can't be part of a plan")
		case current != nil && !sawOld && strings.HasPrefix(line, "new file mode"):
			current.Old = ""
		case current != nil && !sawOld && strings.HasPrefix(line, "deleted file mode"):
			current.New = ""
		case current != nil && !sawOld && strings.HasPrefix(line, "rename from "):
			current.Old = strings.TrimPrefix(line, "rename from ")
		case current != nil && !sawOld && strings.HasPrefix(line, "rename to "):
			current.New = strings.TrimPrefix(line, "rename to ")
		case strings.HasPrefix(line, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ "):
			// A plain unified diff has no `diff --git` line to open a file with.
			if current == nil || sawOld {
				flush()

				current = &FilePatch{}
			}

			oldPath, err := headerPath(line[4:], i+1)
			if err != nil {
				return nil, err
			}

			newPath, err := headerPath(lines[i+1][4:], i+2)
			if err != nil {
				return nil, err
			}

			current.Old, current.New = oldPath, newPath
			sawOld, sawNew = true, true
			i++
		case strings.HasPrefix(line, "@@ "):
			if current == nil || !sawNew {
				return nil, invalid(i+1, "a hunk has no file header (`--- a/…` and `+++ b/…`) above it")
			}

			hunk, next, err := parseHunk(lines, i)
			if err != nil {
				return nil, err
			}

			current.Hunks = append(current.Hunks, hunk)
			i = next - 1
		}
	}

	flush()

	if len(out) == 0 {
		return nil, fmt.Errorf("%w: it changes no files", ErrPatchInvalid)
	}

	for i := range out {
		if out[i].Old == "" && out[i].New == "" {
			return nil, fmt.Errorf("%w: a file is both created and deleted", ErrPatchInvalid)
		}
	}

	return out, nil
}

// gitHeaderPaths reads the paths off a `diff --git a/x b/y` line. They are
// only a first guess, used when the file has no `---` and `+++` lines (a pure
// rename gives its own): a path with a space in it can't be split reliably.
func gitHeaderPaths(line string) (oldPath, newPath string) {
	rest := strings.TrimPrefix(line, "diff --git ")

	before, after, found := strings.Cut(rest, " b/")
	if !found {
		return "", ""
	}

	return strings.TrimPrefix(before, "a/"), after
}

// headerPath reads the path off a `---` or `+++` line, without its `a/` or
// `b/` prefix. /dev/null, meaning the file isn't there, reads as "".
func headerPath(field string, line int) (string, error) {
	// Plain `diff -u` puts a tab and a timestamp after the path.
	field, _, _ = strings.Cut(field, "\t")
	field = strings.TrimRight(field, " ")

	switch {
	case field == devNull:
		return "", nil
	case strings.HasPrefix(field, `"`):
		return "", invalid(line, "quoted paths aren't supported")
	case strings.HasPrefix(field, "a/"), strings.HasPrefix(field, "b/"):
		return field[2:], nil
	case field == "":
		return "", invalid(line, "the file header names no file")
	default:
		return field, nil
	}
}

// parseHunk reads the hunk whose `@@` line is lines[at], and returns the
// index of the first line after it.
func parseHunk(lines []string, at int) (Hunk, int, error) {
	oldStart, oldCount, newCount, err := hunkHeader(lines[at])
	if err != nil {
		return Hunk{}, 0, invalid(at+1, "%v", err)
	}

	hunk := Hunk{OldStart: oldStart}
	i := at + 1

	for (oldCount > 0 || newCount > 0) && i < len(lines) {
		line := lines[i]

		switch {
		case strings.HasPrefix(line, `\`):
			// "\ No newline at end of file" says nothing about the lines.
		case line == "" || line[0] == ' ':
			// Some tools strip the space off an empty context line.
			hunk.Lines = append(hunk.Lines, Line{Op: OpContext, Text: strings.TrimPrefix(line, " ")})
			oldCount--
			newCount--
		case line[0] == '+':
			hunk.Lines = append(hunk.Lines, Line{Op: OpAdd, Text: line[1:]})
			newCount--
		case line[0] == '-':
			hunk.Lines = append(hunk.Lines, Line{Op: OpRemove, Text: line[1:]})
			oldCount--
		default:
			return Hunk{}, 0, invalid(i+1, "the hunk ends before its header says it does")
		}

		i++
	}

	if oldCount != 0 || newCount != 0 {
		return Hunk{}, 0, invalid(at+1, "the hunk's line counts don't match its lines; make patches with `git diff`, not by hand")
	}

	return hunk, i, nil
}

// hunkHeader reads `@@ -12,5 +12,7 @@`. A count that is left out is 1.
func hunkHeader(line string) (oldStart, oldCount, newCount int, err error) {
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[1], "-") || !strings.HasPrefix(fields[2], "+") {
		return 0, 0, 0, errors.New("the hunk header isn't `@@ -start,count +start,count @@`")
	}

	if oldStart, oldCount, err = span(fields[1][1:]); err != nil {
		return 0, 0, 0, err
	}

	if _, newCount, err = span(fields[2][1:]); err != nil {
		return 0, 0, 0, err
	}

	return oldStart, oldCount, newCount, nil
}

func span(s string) (start, count int, err error) {
	first, second, hasCount := strings.Cut(s, ",")

	if start, err = strconv.Atoi(first); err != nil || start < 0 {
		return 0, 0, fmt.Errorf("%q isn't a line number", first)
	}

	count = 1

	if hasCount {
		if count, err = strconv.Atoi(second); err != nil || count < 0 {
			return 0, 0, fmt.Errorf("%q isn't a line count", second)
		}
	}

	return start, count, nil
}
