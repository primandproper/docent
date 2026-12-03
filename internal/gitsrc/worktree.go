package gitsrc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/primandproper/primitives-go/v2/observability"
	"github.com/primandproper/primitives-go/v2/observability/logging"
	"github.com/primandproper/primitives-go/v2/observability/tracing"
)

const worktreeO11yName = "worktree_file_source"

type workingTree struct {
	_      struct{}
	logger logging.Logger
	tracer tracing.Tracer
}

var _ FileSource = (*workingTree)(nil)

// NewWorkingTree returns a FileSource that reads files as they are on disk,
// uncommitted changes included. It ignores ref.
func NewWorkingTree(logger logging.Logger, tracerProvider tracing.Provider) FileSource {
	return &workingTree{
		logger: logging.NewNamedLogger(logger, worktreeO11yName),
		tracer: tracing.NewNamedTracer(tracerProvider, worktreeO11yName),
	}
}

func (w *workingTree) ReadFile(ctx context.Context, root, _, path string) ([]byte, error) {
	_, span := w.tracer.StartSpan(ctx)
	defer span.End()

	clean, err := CleanRelative(path)
	if err != nil {
		return nil, err
	}

	r, err := openRoot(root)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(r)

	f, err := within(r, root, path, clean, r.Open)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(f)

	logger := w.logger.WithValue("root", root).WithValue("path", path)

	info, err := f.Stat()
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "inspecting file")
	}

	if info.IsDir() {
		return nil, fmt.Errorf("%q: %w", path, ErrIsDirectory)
	}

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "reading file")
	}

	return data, nil
}

func (w *workingTree) ReadDir(ctx context.Context, root, _, path string) ([]Entry, error) {
	_, span := w.tracer.StartSpan(ctx)
	defer span.End()

	clean, err := CleanRelative(path)
	if err != nil {
		return nil, err
	}

	r, err := openRoot(root)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(r)

	f, err := within(r, root, path, clean, r.Open)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(f)

	logger := w.logger.WithValue("root", root).WithValue("path", path)

	info, err := f.Stat()
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "inspecting directory")
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("%q: %w", path, ErrNotDirectory)
	}

	dirEntries, err := f.ReadDir(-1)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "reading directory")
	}

	entries := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		if de.Name() == ".git" {
			continue
		}

		entries = append(entries, Entry{Name: de.Name(), IsDir: de.IsDir()})
	}

	SortEntries(entries)

	return entries, nil
}

// SortEntries orders directories first, then by name.
func SortEntries(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}

			return 1
		}

		return strings.Compare(a.Name, b.Name)
	})
}

// Confine returns the absolute path of a root-relative path, symlinks
// resolved, once os.Root has found it inside root. It returns ErrEscapesRoot or
// ErrNotFound without touching anything outside root.
//
// It is for handing a path to another program, where there is no file of ours
// to open: the answer is true when it is given and nothing holds it true
// afterwards. Anything that reads the file itself goes through a FileSource,
// where the check and the open are one step.
func Confine(root, rel string) (string, error) {
	clean, err := CleanRelative(rel)
	if err != nil {
		return "", err
	}

	r, err := openRoot(root)
	if err != nil {
		return "", err
	}
	defer closeQuietly(r)

	if _, err = within(r, root, rel, clean, r.Stat); err != nil {
		return "", err
	}

	resolved, err := filepath.EvalSymlinks(filepath.Join(root, clean))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%q: %w", rel, ErrNotFound)
		}

		return "", fmt.Errorf("resolving %q: %w", rel, err)
	}

	return resolved, nil
}

// openRoot opens the directory every read is confined to. A root that is itself
// a symlink is followed: it is the reader's own folder, not a tour's.
func openRoot(root string) (*os.Root, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("root %q: %w", root, ErrNotFound)
		}

		return nil, fmt.Errorf("opening root %q: %w", root, err)
	}

	return r, nil
}

func closeQuietly(c io.Closer) {
	_ = c.Close() //nolint:errcheck // nothing was written, so a failed close loses nothing
}

// escapesMessage is what os.Root says when a path leaves it. The standard
// library doesn't export the error, so the text is all there is to match. The
// escape tests fail if it ever changes, and until then such a read is still
// refused, only with a plain error.
const escapesMessage = "path escapes from parent"

func escapes(err error) bool {
	var pathErr *fs.PathError

	return errors.As(err, &pathErr) && pathErr.Err != nil && pathErr.Err.Error() == escapesMessage
}

// within runs op, one of r's own methods, on a cleaned root-relative path and
// turns what os.Root answers into this package's errors. rel is the path as
// written, for messages.
//
// os.Root refuses every absolute symlink, even one that points back inside the
// root. Those are followed here, by rewriting the path (settle) and asking
// os.Root again: it is still os.Root that opens whatever is opened.
func within[T any](r *os.Root, root, rel, clean string, op func(string) (T, error)) (T, error) {
	result, err := op(clean)
	if escapes(err) {
		var settled string

		if settled, err = settle(r, root, clean); err == nil {
			result, err = op(settled)
		}
	}

	switch {
	case err == nil:
		return result, nil
	case errors.Is(err, ErrEscapesRoot), escapes(err):
		return result, fmt.Errorf("%q: %w", rel, ErrEscapesRoot)
	case errors.Is(err, fs.ErrNotExist):
		return result, fmt.Errorf("%q: %w", rel, ErrNotFound)
	default:
		return result, fmt.Errorf("resolving %q: %w", rel, err)
	}
}

// maxLinks bounds how many symlinks one path may pass through, as the kernel does.
const maxLinks = 255

// settle rewrites a path os.Root refused into one with no symlinks in it, by
// following each link in turn. An absolute link is followed only when its
// target is written under root (as given, or as it really is). Any other, and
// any ".." that climbs past the root, is ErrEscapesRoot: a link that names the
// root a third way is refused rather than chased around the disk. It only reads
// links, and reads them through r, so it can't be led outside either.
func settle(r *os.Root, root, clean string) (string, error) {
	bases := []string{filepath.Clean(root)}
	if realRoot, err := filepath.EvalSymlinks(root); err == nil && realRoot != bases[0] {
		bases = append(bases, realRoot)
	}

	var done []string

	todo := splitPath(clean)

	for links := 0; len(todo) > 0; {
		part := todo[0]
		todo = todo[1:]

		if part == ".." {
			if len(done) == 0 {
				return "", ErrEscapesRoot
			}

			done = done[:len(done)-1]

			continue
		}

		// done holds no symlinks, so the only link this can meet is part itself.
		name := filepath.Join(append(slices.Clone(done), part)...)

		info, err := r.Lstat(name)
		if err != nil {
			return "", err
		}

		if info.Mode()&fs.ModeSymlink == 0 {
			done = append(done, part)
			continue
		}

		links++
		if links > maxLinks {
			return "", fmt.Errorf("%q: too many links", clean)
		}

		target, err := r.Readlink(name)
		if err != nil {
			return "", err
		}

		if filepath.IsAbs(target) {
			inside, ok := relativeTo(bases, target)
			if !ok {
				return "", ErrEscapesRoot
			}

			done, target = nil, inside
		}

		todo = append(splitPath(target), todo...)
	}

	if len(done) == 0 {
		return ".", nil
	}

	return filepath.Join(done...), nil
}

// relativeTo returns an absolute path as one relative to the first of bases it
// is written under. The rest is left as written, ".." and all, for settle to
// walk: tidying it here would step over any link before a "..".
func relativeTo(bases []string, abs string) (string, bool) {
	for _, base := range bases {
		rest, ok := strings.CutPrefix(abs, base)
		if ok && (rest == "" || os.IsPathSeparator(rest[0]) || os.IsPathSeparator(base[len(base)-1])) {
			return rest, true
		}
	}

	return "", false
}

// splitPath returns a path's components, without the empty ones and the dots.
func splitPath(path string) []string {
	parts := strings.Split(path, string(filepath.Separator))

	return slices.DeleteFunc(parts, func(part string) bool { return part == "" || part == "." })
}

// CleanRelative normalizes a path written in a tour and rejects one that is
// absolute or climbs out of its root. The result uses the OS separator.
func CleanRelative(rel string) (string, error) {
	// Tours recorded on Windows write backslashes.
	slashed := strings.ReplaceAll(rel, `\`, "/")
	if slashed == "" {
		slashed = "."
	}

	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(slashed) {
		return "", fmt.Errorf("%q is absolute: %w", rel, ErrEscapesRoot)
	}

	clean := filepath.Clean(filepath.FromSlash(slashed))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%q: %w", rel, ErrEscapesRoot)
	}

	return clean, nil
}
