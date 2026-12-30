package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/primandproper/docent/internal/diag"

	"github.com/spf13/cobra"
)

func (a *application) newCheckCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "check [paths...]",
		Short: "Fail if a change leaves a tour behind. For CI.",
		Long: "Check holds tours to the code as it is on disk. It fails when an anchor's code\n" +
			"was edited or is gone, or a tour is broken. Code that only moved to other lines\n" +
			"passes, and so do other warnings: `docent validate --strict` reports those.\n\n" +
			"An edit is noticed by an anchor's contentHash, so one without a hash is only\n" +
			"checked for still being there. To clear a failure, read the step, fix what it\n" +
			"says, and run `docent stamp --working-tree`.\n\n" +
			"A path is a .tour file or a folder to search (default: the current folder).\n" +
			"Exit status: 0 clean, 1 not.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.check(cmd.Context(), args)
		},
	}
}

func (a *application) check(ctx context.Context, args []string) error {
	report, err := a.diagnose(ctx, args, true)
	if err != nil {
		return err
	}

	report.Diagnostics = slices.DeleteFunc(report.Diagnostics, func(d diag.Diagnostic) bool {
		return d.Severity != diag.SeverityError && d.Code != diag.CodeContentChanged
	})
	report.count()

	for i := range report.Diagnostics {
		if d := &report.Diagnostics[i]; d.Code == diag.CodeContentChanged {
			d.Hint = "Check the step still describes the code, fix what it says, then run `docent stamp --working-tree`."
		}
	}

	if err = printReport(a.streams.Stdout, report); err != nil {
		return fmt.Errorf("writing report: %w", err)
	}

	if len(report.Diagnostics) > 0 {
		return &exitError{code: ExitErrors}
	}

	return nil
}
