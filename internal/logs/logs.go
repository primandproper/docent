// Package logs opens the log file Docent runs with.
//
// Stdout can't take logs: a CLI's stdout is a machine-readable contract
// (`docent validate --json`) and a GUI app has no terminal. So primitives-go's
// slog logger is pointed at a file in ~/Library/Logs/docent instead. Where
// that file is, who may read it and when it is rotated are decided here.
package logs

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/primandproper/primitives-go/v2/observability/logging"
	pslog "github.com/primandproper/primitives-go/v2/observability/logging/slog"
)

const (
	fileName = "docent.log"
	// maxSize is the size past which the log is rotated at startup. One old
	// file is kept.
	maxSize = 5 << 20
)

// DefaultDir is where logs go on macOS: ~/Library/Logs/docent.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding the home directory: %w", err)
	}

	return filepath.Join(home, "Library", "Logs", "docent"), nil
}

// Open creates dir if needed and returns a logger appending to docent.log in
// it, a slog.Logger on the same file (for libraries that want one), and the
// file to close on exit. The two write whole lines to a file opened for
// appending, so their lines never interleave.
func Open(dir string, level logging.Level) (log logging.Logger, system *slog.Logger, file io.Closer, err error) {
	if err = os.MkdirAll(dir, 0o750); err != nil {
		return nil, nil, nil, fmt.Errorf("creating log directory: %w", err)
	}

	path := filepath.Join(dir, fileName)

	if info, statErr := os.Stat(path); statErr == nil && info.Size() > maxSize {
		if err = os.Rename(path, path+".1"); err != nil {
			return nil, nil, nil, fmt.Errorf("rotating log file: %w", err)
		}
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("opening log file: %w", err)
	}

	return pslog.NewSlogLogger(level, pslog.WithWriter(f)), systemLogger(f, level), f, nil
}

// systemLogger returns a plain slog.Logger writing JSON lines to w at level.
func systemLogger(w io.Writer, level logging.Level) *slog.Logger {
	var slogLevel slog.Level

	switch level {
	case logging.DebugLevel:
		slogLevel = slog.LevelDebug
	case logging.WarnLevel:
		slogLevel = slog.LevelWarn
	case logging.ErrorLevel:
		slogLevel = slog.LevelError
	case logging.InfoLevel:
		slogLevel = slog.LevelInfo
	}

	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slogLevel}))
}
