package cli

import (
	"github.com/primandproper/primitives-go/v2/version"
)

// devVersion is what a build that wasn't stamped calls itself.
const devVersion = "dev"

// buildVersion is the release this binary was built as. A release build
// stamps primitives-go's version package at link time (scripts/package.sh);
// anything else is a development build.
func buildVersion() string {
	if version.Version == "" {
		return devVersion
	}

	return version.Version
}

// buildDetail is the version with the commit it was built from, when that
// was stamped: what a bug report wants.
func buildDetail() string {
	out := buildVersion()

	if version.CommitHash == "" {
		return out
	}

	commit := version.CommitHash
	if len(commit) > 12 {
		commit = commit[:12]
	}

	out += " (commit " + commit

	if version.CommitTime != "" {
		out += ", " + version.CommitTime
	}

	return out + ")"
}
