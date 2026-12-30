package anchor

import (
	"context"
	"errors"
	"fmt"

	"github.com/primandproper/docent/internal/diag"
	"github.com/primandproper/docent/internal/gitsrc"

	"github.com/primandproper/primitives-go/v3/observability"
	"github.com/primandproper/primitives-go/v3/observability/logging"
	"github.com/primandproper/primitives-go/v3/observability/tracing"
)

const o11yName = "anchor_resolver"

type (
	// Request names a file and where in it to point.
	Request struct {
		_ struct{}
		// Drift, when set, asks for the anchor to be followed forward from
		// the commit the tour was written against. Ref must be its Tip.
		Drift *Drift
		// Root is the directory File is relative to.
		Root string
		// Ref is the git revision to read at, or "" for the working tree.
		Ref  string
		File string
		// ContentHash is the anchored text's recorded hash, if the tour has one.
		ContentHash string
		Spec        Spec
	}

	// Resolution is a Request answered: the file's content and where the
	// anchor landed in it.
	Resolution struct {
		_ struct{}
		// Then is the code as it was at the stamp, when it has since changed
		// or been removed.
		Then *Then
		// Removed is the commit that removed the code, when one was found.
		Removed *gitsrc.Commit
		// File is the path the anchor resolved in: the request's, unless the
		// file was renamed since the stamp.
		File string
		// Content is nil when the file couldn't be read.
		Content  []byte
		Location Location
		// LineCount is the number of lines in Content.
		LineCount int
	}

	// Resolver turns anchors into concrete ranges.
	Resolver interface {
		Resolve(ctx context.Context, req *Request) (*Resolution, error)
	}

	resolver struct {
		_      struct{}
		source gitsrc.FileSource
		// git is set when source can answer history questions, which is what
		// following drift needs.
		git    gitsrc.Git
		logger logging.Logger
		tracer tracing.Tracer
	}
)

var _ Resolver = (*resolver)(nil)

// NewResolver returns a Resolver that reads files through source. Anchors are
// only followed forward from a stamp when source is a gitsrc.Git.
func NewResolver(source gitsrc.FileSource, logger logging.Logger, tracerProvider tracing.Provider) Resolver {
	git, _ := source.(gitsrc.Git) //nolint:errcheck // a plain FileSource simply can't follow drift

	return &resolver{
		source: source,
		git:    git,
		logger: logging.NewNamedLogger(logger, o11yName),
		tracer: tracing.NewNamedTracer(tracerProvider, o11yName),
	}
}

// Resolve reads the file and locates the anchor in it. A file that is missing
// or outside its root is an answer (status missing), not an error.
func (r *resolver) Resolve(ctx context.Context, req *Request) (*Resolution, error) {
	ctx, span := r.tracer.StartSpan(ctx)
	defer span.End()

	logger := r.logger.WithValues(map[string]any{"root": req.Root, "ref": req.Ref, "file": req.File})

	content, err := r.source.ReadFile(ctx, req.Root, req.Ref, req.File)

	// Code that still matches its recorded hash is what the tour describes,
	// however old the stamp is: a tour updated in the same change as its code
	// has a hash newer than its stamp.
	if err == nil && req.ContentHash != "" {
		if res := locateHashed(content, req); res.Location.Status != StatusChanged && res.Location.Status != StatusMissing {
			return res, nil
		}
	}

	if req.Drift != nil && r.git != nil && req.Drift.Stamp != req.Drift.Tip {
		followed, followErr := r.relocate(ctx, req)
		if followErr != nil {
			return nil, observability.PrepareAndLogError(followErr, logger, span, "following anchor from its stamp")
		}

		if followed != nil {
			return followed, nil
		}
	}

	if err != nil {
		loc := Location{Status: StatusMissing}

		switch {
		case errors.Is(err, gitsrc.ErrEscapesRoot):
			loc.Problem = diag.CodePathEscapesRoot
			loc.Detail = fmt.Sprintf("%q resolves outside its root and was not read", req.File)
		case errors.Is(err, gitsrc.ErrNotFound):
			loc.Problem = diag.CodeFileMissing
			loc.Detail = fmt.Sprintf("%q does not exist", req.File)
		case errors.Is(err, gitsrc.ErrIsDirectory):
			loc.Problem = diag.CodeFileMissing
			loc.Detail = fmt.Sprintf("%q is a directory, not a file", req.File)
		default:
			return nil, observability.PrepareAndLogError(err, logger, span, "reading anchored file")
		}

		logger.WithValue("problem", string(loc.Problem)).Debug("anchored file is unavailable")

		return &Resolution{File: req.File, Location: loc}, nil
	}

	return locateHashed(content, req), nil
}

// locateHashed locates an anchor in a file and holds what it finds to the
// recorded hash, if there is one. Code that only changed lines is moved.
func locateHashed(content []byte, req *Request) *Resolution {
	lines := SplitLines(content)
	res := &Resolution{File: req.File, Content: content, Location: Locate(lines, req.Spec), LineCount: len(lines)}
	loc := &res.Location

	if req.ContentHash == "" || (loc.Status != StatusOK && loc.Status != StatusMoved) || loc.Range.StartLine < 1 {
		return res
	}

	if Hash(lines, loc.Range) == req.ContentHash {
		return res
	}

	if by, ok := findHash(lines, loc.Range, req.ContentHash); ok {
		loc.Range = shift(loc.Range, by)
		loc.Offset += by
		loc.Status, loc.Problem = StatusMoved, diag.CodeAnchorMoved
		loc.Detail = fmt.Sprintf("the same code is %+d lines from where the anchor points", loc.Offset)

		return res
	}

	loc.Status, loc.Problem = StatusChanged, diag.CodeContentChanged
	loc.Detail = "this code changed since the step was written"

	return res
}
