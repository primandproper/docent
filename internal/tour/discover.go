package tour

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Extension is the file extension of a tour.
const Extension = ".tour"

// tourDirs are the places CodeTour looks for tours, relative to a workspace root.
var tourDirs = []string{".tours", filepath.Join(".vscode", "tours"), filepath.Join(".github", "tours")}

// depth says how far below a folder to look.
type depth int

const (
	// everything is the whole tree: a CodeTour location holds only tours.
	everything depth = iota
	// own is the folder's own files and no further.
	own
	// folder is the tree below a folder someone pointed at, minus what
	// can't be a tours folder: hidden folders, node_modules, and checkouts
	// nested inside it.
	folder
)

// Discover lists the tour files under root and each extra path. A folder is
// searched as given: its own tours and those of the folders under it. A
// folder that has one of CodeTour's locations is a workspace, and then only
// those locations and its own top level are searched, so opening a checkout
// doesn't crawl all of it. Paths come back absolute and sorted.
func Discover(root string, extraPaths ...string) ([]string, error) {
	seen := map[string]struct{}{}

	var out []string

	collect := func(dir string, how depth) error {
		err := walk(dir, how, func(path string, d fs.DirEntry) error {
			if _, dup := seen[path]; !dup && !d.IsDir() && strings.HasSuffix(d.Name(), Extension) {
				seen[path] = struct{}{}
				out = append(out, path)
			}

			return nil
		})
		if err != nil {
			return fmt.Errorf("looking for tours in %q: %w", dir, err)
		}

		return nil
	}

	for _, base := range append([]string{root}, extraPaths...) {
		abs, err := filepath.Abs(base)
		if err != nil {
			return nil, fmt.Errorf("resolving %q: %w", base, err)
		}

		locations := codeTourDirs(abs)
		for _, dir := range locations {
			if err = collect(dir, everything); err != nil {
				return nil, err
			}
		}

		// CodeTour's single `.tour` at a workspace root is one of the
		// folder's own files, so this finds it too.
		if err = collect(abs, searchDepth(locations)); err != nil {
			return nil, err
		}
	}

	slices.Sort(out)

	return out, nil
}

// codeTourDirs lists the CodeTour locations that exist under a folder.
func codeTourDirs(abs string) []string {
	var out []string

	for _, d := range tourDirs {
		dir := filepath.Join(abs, d)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			out = append(out, dir)
		}
	}

	return out
}

// searchDepth is how far to look into a folder itself, given the CodeTour
// locations it has.
func searchDepth(locations []string) depth {
	if len(locations) > 0 {
		return own
	}

	return folder
}

// prunable reports whether a folder below a searched one is skipped.
func prunable(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

// walk visits dir and what is under it, as far as how allows. A missing dir
// is not an error, and neither is anything unreadable below it: that part is
// skipped.
func walk(dir string, how depth, visit func(path string, d fs.DirEntry) error) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			switch {
			case path != dir:
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}

				return nil
			case errors.Is(err, fs.ErrNotExist):
				return fs.SkipAll
			default:
				return err
			}
		}

		if d.IsDir() && path != dir {
			switch how {
			case own:
				return fs.SkipDir
			case folder:
				if prunable(d.Name()) {
					return fs.SkipDir
				}

				if _, statErr := os.Lstat(filepath.Join(path, ".git")); statErr == nil {
					return fs.SkipDir
				}
			case everything:
			}
		}

		return visit(path, d)
	})
}

// RootFor returns the directory a tour's CodeTour-style `file` paths are
// relative to: the folder containing `.tours/` (or `.vscode/`, `.github/`),
// which is CodeTour's workspace root. A tour outside those locations is rooted
// at its own directory.
func RootFor(tourPath string) string {
	return WorkspaceRoot(filepath.Dir(tourPath))
}

// WorkspaceRoot returns the workspace a folder belongs to: the folder holding
// the CodeTour location it is, or is inside. Any other folder is its own.
func WorkspaceRoot(dir string) string {
	for cur := dir; ; cur = filepath.Dir(cur) {
		for _, td := range tourDirs {
			if strings.HasSuffix(cur, string(filepath.Separator)+td) {
				return strings.TrimSuffix(cur, string(filepath.Separator)+td)
			}
		}

		if cur == filepath.Dir(cur) {
			return dir
		}
	}
}

// FolderName is what to call an opened folder: its own name, led by its
// workspace's when it is a tours folder inside one, so two repos' `.tours`
// can be told apart.
func FolderName(dir string) string {
	if home := WorkspaceRoot(dir); home != dir {
		if rel, err := filepath.Rel(filepath.Dir(home), dir); err == nil {
			return rel
		}
	}

	return filepath.Base(dir)
}
