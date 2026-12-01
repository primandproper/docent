package logs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/primandproper/primitives-go/v2/observability/logging"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

func TestOpen(T *testing.T) {
	T.Parallel()

	T.Run("both loggers append whole JSON lines to docent.log", func(t *testing.T) {
		t.Parallel()

		dir := filepath.Join(t.TempDir(), "logs")

		logger, system, file, err := Open(dir, logging.InfoLevel)
		must.NoError(t, err)

		logger.WithName("walk").WithValue("tour", "a.tour").Info("resolved a step")
		logger.Debug("below the level")
		system.Info("from a library")
		must.NoError(t, file.Close())

		written, err := os.ReadFile(filepath.Join(dir, fileName))
		must.NoError(t, err)

		lines := strings.Split(strings.TrimSpace(string(written)), "\n")
		must.Len(t, 2, lines)

		var first, second map[string]any
		must.NoError(t, json.Unmarshal([]byte(lines[0]), &first))
		must.NoError(t, json.Unmarshal([]byte(lines[1]), &second))

		test.Eq(t, "resolved a step", first["msg"])
		test.Eq(t, "a.tour", first["tour"])
		test.Eq(t, "walk", first[logging.LoggerNameKey])
		test.Eq(t, "from a library", second["msg"])
	})

	T.Run("the log file is the reader's alone", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()

		_, _, file, err := Open(dir, logging.InfoLevel)
		must.NoError(t, err)
		must.NoError(t, file.Close())

		info, err := os.Stat(filepath.Join(dir, fileName))
		must.NoError(t, err)
		test.Eq(t, os.FileMode(0o600), info.Mode().Perm())
	})

	T.Run("a log past its size is rotated at startup, keeping one old file", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		path := filepath.Join(dir, fileName)
		must.NoError(t, os.WriteFile(path, make([]byte, maxSize+1), 0o600))

		logger, _, file, err := Open(dir, logging.InfoLevel)
		must.NoError(t, err)

		logger.Info("a fresh file")
		must.NoError(t, file.Close())

		old, err := os.Stat(path + ".1")
		must.NoError(t, err)
		test.Eq(t, int64(maxSize+1), old.Size())

		fresh, err := os.Stat(path)
		must.NoError(t, err)
		test.Less(t, int64(maxSize), fresh.Size())
	})
}
