package cli

import (
	"testing"

	"github.com/primandproper/primitives-go/v2/version"

	"github.com/shoenig/test"
)

// These subtests set link-time variables, so they run one after another.
func TestBuildInfo(T *testing.T) { //nolint:paralleltest // it changes package-level build variables
	restore := func(t *testing.T) {
		t.Helper()

		v, hash, at := version.Version, version.CommitHash, version.CommitTime
		t.Cleanup(func() { version.Version, version.CommitHash, version.CommitTime = v, hash, at })
	}

	T.Run("an unstamped build is a development build", func(t *testing.T) { //nolint:paralleltest // see above
		restore(t)

		version.Version, version.CommitHash, version.CommitTime = "", "", ""

		test.Eq(t, "dev", buildVersion())
		test.Eq(t, "dev", buildDetail())
	})

	T.Run("a release names its version, and its commit in detail", func(t *testing.T) { //nolint:paralleltest // see above
		restore(t)

		version.Version = "v1.2.3"
		version.CommitHash = "0123456789abcdef0123456789abcdef01234567"
		version.CommitTime = "2026-12-01T00:00:00Z"

		test.Eq(t, "v1.2.3", buildVersion())
		test.Eq(t, "v1.2.3 (commit 0123456789ab, 2026-12-01T00:00:00Z)", buildDetail())
	})
}
