package tour

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/primandproper/primitives-go/v2/observability/logging"

	"github.com/fsnotify/fsnotify"
)

// watchDebounce groups the burst of events one save produces into one reload.
const watchDebounce = 75 * time.Millisecond

// tourDirParents are the names directly under a workspace root that can lead
// to tours. Changes to anything else at that level are none of our business.
var tourDirParents = []string{".tours", ".vscode", ".github", Extension}

// maxWatchedDirs caps how much of one searched folder is watched. A folder of
// tours is nowhere near it; a big checkout with no tours yet would be, and
// every watched file costs a file descriptor.
const maxWatchedDirs = 1024

// Watch calls onChange, debounced, whenever a tour or anything beside one
// (a body file, a map) changes under root or the extra paths, until ctx is
// done. It returns once the watch is established; watching carries on in the
// background.
func Watch(ctx context.Context, logger logging.Logger, onChange func(), root string, extraPaths ...string) error {
	logger = logging.NewNamedLogger(logger, "tour_watcher")

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("starting file watcher: %w", err)
	}

	bases := map[string]bool{}

	for _, base := range append([]string{root}, extraPaths...) {
		abs, absErr := filepath.Abs(base)
		if absErr != nil {
			continue
		}

		// The base itself is watched so a tours folder created later is noticed.
		if addErr := watcher.Add(abs); addErr != nil {
			logger.WithValue("dir", abs).WithError(addErr).Debug("not watching folder")
			continue
		}

		// What is watched is what Discover searches.
		locations := codeTourDirs(abs)
		for _, dir := range locations {
			addTree(watcher, dir, everything)
		}

		how := searchDepth(locations)
		bases[abs] = how == folder

		addTree(watcher, abs, how)
	}

	go func() {
		defer func() {
			if closeErr := watcher.Close(); closeErr != nil {
				logger.Error("closing file watcher", closeErr)
			}
		}()

		var (
			timer   *time.Timer
			pending <-chan time.Time
		)

		for {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}

				if !relevant(event, bases) {
					continue
				}

				if event.Has(fsnotify.Create) {
					// A new CodeTour location is watched whole, any other
					// folder as far as Discover would look into it, and a
					// skipped one (.git, say) not at all.
					switch name := filepath.Base(event.Name); {
					case slices.Contains(tourDirParents, name):
						addTree(watcher, event.Name, everything)
					case !prunable(name):
						addTree(watcher, event.Name, folder)
					}
				}

				if timer == nil {
					timer = time.NewTimer(watchDebounce)
				} else {
					timer.Reset(watchDebounce)
				}

				pending = timer.C
			case <-pending:
				pending = nil

				onChange()
			case watchErr, ok := <-watcher.Errors:
				if !ok {
					return
				}

				logger.Error("watching tours", watchErr)
			}
		}
	}()

	return nil
}

// relevant filters out changes directly inside a searched folder that can't
// affect tours. bases maps each one to whether it is searched as a folder of
// tours, where anything but a skipped folder may matter (a step's body, a
// map), rather than as a workspace, where only its tours and CodeTour's
// locations do.
func relevant(event fsnotify.Event, bases map[string]bool) bool {
	if event.Op == fsnotify.Chmod {
		return false
	}

	ofTours, isBase := bases[filepath.Dir(event.Name)]
	if !isBase {
		return true
	}

	name := filepath.Base(event.Name)

	switch {
	case slices.Contains(tourDirParents, name), strings.HasSuffix(name, Extension):
		return true
	default:
		return ofTours && !prunable(name)
	}
}

// addTree watches dir and the directories under it, as far as Discover would
// look. fsnotify isn't recursive, and a missing dir is fine: it is picked up
// when it appears.
func addTree(watcher *fsnotify.Watcher, dir string, how depth) {
	watched := 0

	//nolint:errcheck // best effort: an unwatchable folder just doesn't live-reload
	_ = walk(dir, how, func(path string, d fs.DirEntry) error {
		if !d.IsDir() {
			return nil
		}

		watched++
		if watched > maxWatchedDirs {
			return fs.SkipAll
		}

		_ = watcher.Add(path)

		return nil
	})
}
