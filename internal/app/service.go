// Package app is the desktop app: a thin Wails binding layer over the same
// services the CLI calls. It is the trust boundary, so every argument that
// arrives from the frontend is validated here, whatever the frontend did.
package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/primandproper/docent/internal/anchor"
	"github.com/primandproper/docent/internal/core"
	"github.com/primandproper/docent/internal/diag"
	"github.com/primandproper/docent/internal/editor"
	"github.com/primandproper/docent/internal/flags"
	"github.com/primandproper/docent/internal/gitsrc"
	"github.com/primandproper/docent/internal/grafana"
	"github.com/primandproper/docent/internal/library"
	"github.com/primandproper/docent/internal/links"
	"github.com/primandproper/docent/internal/orderedjson"
	"github.com/primandproper/docent/internal/stamp"
	"github.com/primandproper/docent/internal/tour"
	"github.com/primandproper/docent/internal/validate"
	"github.com/primandproper/docent/internal/walk"

	"github.com/primandproper/primitives-go/v2/observability"
	"github.com/primandproper/primitives-go/v2/observability/logging"
	"github.com/primandproper/primitives-go/v2/observability/tracing"
)

const (
	o11yName = "app_service"
	// tourKey is the log key for the tour a call is about.
	tourKey = "tour"
	// stepKey is the log key for the step a call is about.
	stepKey = "step"

	// maxFileSize is the largest file the code pane is sent. Past it the step
	// says so instead of shipping the bytes to the webview.
	maxFileSize = 8 << 20
)

var (
	// ErrUnknownTour is returned for a tour path no open folder discovered.
	ErrUnknownTour = errors.New("not a tour in a folder that is open")
	// ErrTourUnreadable is returned when a tour can't be parsed at all.
	ErrTourUnreadable = errors.New("tour could not be read")
	// ErrNotAFile is returned when a step with no file is asked to open in an editor.
	ErrNotAFile = errors.New("this step doesn't point at a file")
	// ErrNoHost is returned when a folder can't be opened from here.
	ErrNoHost = errors.New("a folder can't be opened from inside the app")
	// ErrNoMapWindow is returned when there is no desktop shell to open the map window.
	ErrNoMapWindow = errors.New("the map can't be given a window of its own here")
	// ErrBadLink is returned for a docent:// link that isn't one Docent understands.
	ErrBadLink = errors.New("not a docent link")
	// ErrNotCloneable is returned for a repo that is already here, or whose
	// remote isn't a plain https or ssh git URL.
	ErrNotCloneable = errors.New("this repo can't be cloned from the app")
	// ErrNotRead is returned when a review is asked for before every step of
	// the tour has been read in this session.
	ErrNotRead = errors.New("this tour hasn't been read through yet")
	// ErrBadName is returned for a reviewer's name that can't be recorded.
	ErrBadName = errors.New("not a name a review can be signed with")
	// ErrBadVariable is returned for a variable or value the tour doesn't allow.
	ErrBadVariable = errors.New("not a value this tour's variable accepts")
)

type (
	// Folder is one of the folders of tours the app is showing.
	Folder struct {
		_ struct{} `json:"-"`
		// Root is the folder's absolute path. It identifies the folder.
		Root string `json:"root"`
		Name string `json:"name"`
		// Problem says why the folder shows no tours, when it can't be read.
		Problem string `json:"problem"`
		// Saved is set for a folder kept in the library, which is there
		// again next time. One opened from the command line, or by a link,
		// lasts until the app quits unless it is kept.
		Saved bool `json:"saved"`
	}

	// TourSummary is one row of the tour picker.
	TourSummary struct {
		_ struct{} `json:"-"`
		// Path identifies the tour in later calls.
		Path string `json:"path"`
		// Folder is the Root of the folder the tour was found in.
		Folder string `json:"folder"`
		// DisplayPath is Path relative to its folder, when it is inside it.
		DisplayPath string   `json:"displayPath"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
		// Repos are the logical names of the repos the tour touches.
		Repos []string `json:"repos"`
		Steps int      `json:"steps"`
		// Errors and Warnings count the tour's diagnostics: its health.
		Errors   int `json:"errors"`
		Warnings int `json:"warnings"`
		// Unreadable is set when the file couldn't be parsed at all.
		Unreadable bool `json:"unreadable"`
		// Unreviewed is set for an AI-drafted tour nobody has vouched for.
		Unreviewed bool `json:"unreviewed"`
		IsPrimary  bool `json:"isPrimary"`
	}

	// StepSummary is what the step rail needs to know about a step.
	StepSummary struct {
		_      struct{}      `json:"-"`
		Kind   walk.Kind     `json:"kind"`
		Status anchor.Status `json:"status"`
	}

	// VarView is a link variable as the picker shows it.
	VarView struct {
		_           struct{} `json:"-"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		// Value is the effective value, and Source where it came from.
		Value   string   `json:"value"`
		Source  string   `json:"source"`
		Choices []string `json:"choices"`
		// Locked is set when the value was given on the command line, which
		// outranks the picker.
		Locked bool `json:"locked"`
	}

	// TourView is an opened tour.
	TourView struct {
		_           struct{}          `json:"-"`
		Tour        *tour.Tour        `json:"tour"`
		Diagnostics []diag.Diagnostic `json:"diagnostics"`
		// Steps runs parallel to Tour.Steps.
		Steps []StepSummary `json:"steps"`
		Vars  []VarView     `json:"vars"`
		// Map is the tour's system map as Mermaid source, or "".
		Map string `json:"map"`
		// MapProblem says why a map the tour names isn't shown.
		MapProblem string `json:"mapProblem"`
		// Repos is where each of the tour's repos stands on this machine.
		Repos []walk.RepoState `json:"repos"`
		// Review is how far the reader is from being able to vouch for the tour.
		Review ReviewState `json:"review"`
		// WorkingTree is set while files are read from disk, not at each ref.
		WorkingTree bool `json:"workingTree"`
		// FlagStatus is set when the reader set LaunchDarkly up, with a token
		// or by configuring it, so this tour's flag cards have something to
		// say. When it isn't, they are plain link cards.
		FlagStatus bool `json:"flagStatus"`
		// GrafanaStatus is the same for Grafana: set when the reader gave it
		// a token or a host, so a grafana card that names an alert or a
		// dashboard has something to say.
		GrafanaStatus bool `json:"grafanaStatus"`
	}

	// ReviewState is what stands between the reader and marking a tour
	// reviewed. A review says "I walked this and it is right", so it is only
	// offered once every step has been read since the tour was last opened
	// unchanged, in this run of the app.
	ReviewState struct {
		_ struct{} `json:"-"`
		// Name is the reviewer's name to offer: git's user.name, or "".
		Name string `json:"name"`
		// Blocker says why the tour can't be reviewed yet, or is "" when it can.
		Blocker string `json:"blocker"`
		// Read runs parallel to the tour's steps: which have been read.
		Read []bool `json:"read"`
		// Available is false for a plain CodeTour file, which has no reviews.
		Available bool `json:"available"`
		// Ready is set once nothing stands in the way.
		Ready bool `json:"ready"`
	}

	// progress is how much of one tour has been read. It is never saved: a
	// read-through has to happen in one sitting.
	progress struct {
		_ struct{}
		// mark identifies the tour's text, so an edit starts the read again.
		mark string
		// problem is what, other than unread steps, blocks a review.
		problem string
		name    string
		read    []bool
	}

	// StepView is one step resolved against the code, ready to render.
	StepView struct {
		_    struct{}  `json:"-"`
		Kind walk.Kind `json:"kind"`
		// Path is the step's file or directory, relative to its root.
		Path string `json:"path"`
		// Content is the file's text, for file steps.
		Content string `json:"content"`
		// Unavailable says why Content is empty when the file exists but
		// can't be shown (binary, or too large).
		Unavailable string `json:"unavailable"`
		// Readme is the directory's README, for directory steps.
		Readme string `json:"readme"`
		// Body is the step's Markdown body file. When empty, the step's
		// description is the narrative.
		Body string `json:"body"`
		// BodyProblem says why a body file couldn't be shown.
		BodyProblem string `json:"bodyProblem"`
		// Repo is the logical repo the step lives in, when the tour names one.
		Repo string `json:"repo"`
		// Ref is what the code is being read at.
		Ref *walk.Ref `json:"ref"`
		// Then is the anchored code as it was when the tour was written, when
		// it has changed or been removed since.
		Then *anchor.Then `json:"then"`
		// Removed is the commit that removed the code, when one was found.
		Removed *gitsrc.Commit `json:"removed"`
		// Permalink is a GitHub URL for the anchored lines at the commit being
		// read, or "" when there isn't one.
		Permalink string `json:"permalink"`
		// CloneCommand fetches the step's repo when it isn't checked out,
		// quoted for pasting into a shell.
		CloneCommand string         `json:"cloneCommand"`
		Entries      []gitsrc.Entry `json:"entries"`
		Links        []links.Card   `json:"links"`
		// Anchors are the step's extra code references, shown as tabs.
		Anchors  []AnchorView    `json:"anchors"`
		Location anchor.Location `json:"location"`
		Index    int             `json:"index"`
	}

	// AnchorView is one of a step's extra anchors, ready to show as a tab.
	AnchorView struct {
		_            struct{}        `json:"-"`
		Ref          *walk.Ref       `json:"ref"`
		Then         *anchor.Then    `json:"then"`
		Removed      *gitsrc.Commit  `json:"removed"`
		Label        string          `json:"label"`
		Repo         string          `json:"repo"`
		Path         string          `json:"path"`
		Content      string          `json:"content"`
		Unavailable  string          `json:"unavailable"`
		Permalink    string          `json:"permalink"`
		CloneCommand string          `json:"cloneCommand"`
		Location     anchor.Location `json:"location"`
	}

	// FileView is a file opened from the file-tree drawer.
	FileView struct {
		_           struct{} `json:"-"`
		Path        string   `json:"path"`
		Content     string   `json:"content"`
		Unavailable string   `json:"unavailable"`
	}

	// Service is the API the frontend calls.
	// LaunchRequest is a tour the app was asked to open from outside: by
	// `docent open`, or by a docent:// link.
	LaunchRequest struct {
		_ struct{} `json:"-"`
		// Tour is the tour's path, or "" when there is nothing to open.
		Tour string `json:"tour"`
		// Step is the id (or 1-based number) of the step to start at, or "".
		Step string `json:"step"`
	}

	// Host is what the service needs from the desktop shell around it.
	Host struct {
		_ struct{}
		// Rebuild assembles the services for a folder.
		Rebuild func(root string) (*core.Core, error)
		// Launcher makes the editor launcher for a folder, whose docent.json
		// may have editor rules of its own. Nil leaves every folder with the
		// launcher the service was given.
		Launcher func(services *core.Core) editor.Launcher
		// ChooseFolder asks the reader to pick a folder. "" means they cancelled.
		ChooseFolder func() (string, error)
		// Opened is told the folders that are open whenever that changes, to
		// move the file watcher and retitle the window.
		Opened func(folders []*core.Core)
		// ToggleMapWindow opens the window that shows only the system map, or
		// closes it if it is open.
		ToggleMapWindow func()
	}

	Service struct {
		_ struct{}
		// bare is the set of services that belongs to no folder. It answers
		// for a tour no open folder has, so nothing has to check for nil.
		bare     *core.Core
		host     *Host
		library  library.Store
		pending  LaunchRequest
		launcher editor.Launcher
		logger   logging.Logger
		tracer   tracing.Tracer
		open     map[string]*tour.Tour
		progress map[string]*progress
		// write saves a tour. Tests replace it.
		write func(path string, raw *orderedjson.Value) error
		// folders are the open folders, in the order the picker shows them.
		folders []*folder
		mu      sync.Mutex
		// workingTree mirrors the walkers' toggle, for reporting.
		workingTree bool
	}
)

// NewService returns the frontend-facing service. With a root, that folder is
// open and services are its own; with "", no folder is open and services
// belong to none.
func NewService(root string, services *core.Core, launcher editor.Launcher, logger logging.Logger, tracerProvider tracing.Provider) *Service {
	s := &Service{
		bare:     services,
		launcher: launcher,
		logger:   logging.NewNamedLogger(logger, o11yName),
		tracer:   tracing.NewNamedTracer(tracerProvider, o11yName),
		open:     map[string]*tour.Tour{},
		progress: map[string]*progress{},
		write:    tour.Write,
	}

	if root != "" {
		s.folders = []*folder{{root: root, core: services}}
	}

	return s
}

// setHost connects the service to the desktop shell. Without one, the folder
// can't be changed from inside the app. It and the other unexported methods
// below are unexported on purpose: every exported method of Service is
// callable from the webview.
func (s *Service) setHost(host *Host) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.host = host
}

// request queues a tour to open, for the frontend to pick up with Launch.
func (s *Service) request(request LaunchRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.pending = request
}

// Launch hands over the tour the app was asked to open from outside, once.
func (s *Service) Launch() LaunchRequest {
	s.mu.Lock()
	defer s.mu.Unlock()

	request := s.pending
	s.pending = LaunchRequest{}

	return request
}

// ToggleMapWindow pops the system map out into a window of its own, or closes
// that window if it is open. It takes nothing from the caller: the window is
// always the app's own frontend.
func (s *Service) ToggleMapWindow(ctx context.Context) error {
	_, span := s.tracer.StartSpan(ctx)
	defer span.End()

	s.mu.Lock()
	host := s.host
	s.mu.Unlock()

	if host == nil || host.ToggleMapWindow == nil {
		return observability.PrepareAndLogError(ErrNoMapWindow, s.logger, span, "toggling the map window")
	}

	host.ToggleMapWindow()

	return nil
}

// openLink handles a docent://open link, which names a tour and a step in its query. The link is untrusted:
// all it can do is make the app open a .tour file that exists, which is no
// more than the reader could do by opening the folder it is in.
func (s *Service) openLink(ctx context.Context, link string) error {
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "docent" || parsed.Host != "open" {
		return fmt.Errorf("%q: %w", link, ErrBadLink)
	}

	tourPath := parsed.Query().Get("tour")
	if tourPath == "" || !filepath.IsAbs(tourPath) || filepath.Ext(tourPath) != tour.Extension {
		return fmt.Errorf("%q: the tour must be an absolute path to a .tour file: %w", link, ErrBadLink)
	}

	tourPath = filepath.Clean(tourPath)

	if info, statErr := os.Stat(tourPath); statErr != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%q: no such tour: %w", link, ErrBadLink)
	}

	return s.requestTour(ctx, tourPath, parsed.Query().Get("step"))
}

// requestTour queues a tour to open, first opening its folder if no folder
// that is open has it.
func (s *Service) requestTour(ctx context.Context, tourPath, step string) error {
	if err := s.known(ctx, tourPath); err != nil {
		if err = s.openFolder(ctx, tour.RootFor(tourPath), false); err != nil {
			return err
		}
	}

	s.request(LaunchRequest{Tour: tourPath, Step: step})

	return nil
}

// ListTours discovers every open folder's tours and summarizes each for the
// picker, folder by folder.
func (s *Service) ListTours(ctx context.Context) ([]TourSummary, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	// Listing is what a reload does first, so this is where a fetch or a new
	// commit since the last look gets noticed.
	folders, err := s.rediscover(ctx, true)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, s.logger, span, "discovering tours")
	}

	summaries := []TourSummary{}

	for i := range folders {
		f := &folders[i]
		start := len(summaries)

		for _, path := range f.known {
			summary, sumErr := s.summarize(ctx, f, path)
			if sumErr != nil {
				return nil, observability.PrepareAndLogError(sumErr, s.logger.WithValue(tourKey, path), span, "summarizing tour")
			}

			summaries = append(summaries, summary)
		}

		// Primary tours lead their folder, as they do in CodeTour.
		slices.SortStableFunc(summaries[start:], func(a, b TourSummary) int {
			switch {
			case a.IsPrimary && !b.IsPrimary:
				return -1
			case b.IsPrimary && !a.IsPrimary:
				return 1
			default:
				return 0
			}
		})
	}

	s.logger.WithValue("count", len(summaries)).Info("listed tours")

	return summaries, nil
}

func (s *Service) summarize(ctx context.Context, f *folder, path string) (TourSummary, error) {
	summary := TourSummary{Path: path, Folder: f.root, DisplayPath: path, Tags: []string{}, Repos: []string{}}

	if rel, err := filepath.Rel(f.root, path); err == nil && filepath.IsLocal(rel) {
		summary.DisplayPath = rel
	}

	diags, err := f.core.Validator.Tour(ctx, path)
	if err != nil {
		return summary, fmt.Errorf("validating tour: %w", err)
	}

	for i := range diags {
		if diags[i].Severity == diag.SeverityError {
			summary.Errors++
		} else {
			summary.Warnings++
		}
	}

	t, _, err := f.core.Store.Load(ctx, path)
	if err != nil {
		return summary, fmt.Errorf("loading tour: %w", err)
	}

	if t == nil {
		summary.Unreadable = true
		summary.Title = filepath.Base(path)

		return summary, nil
	}

	summary.Title = t.Title
	summary.Description = t.Description
	summary.Steps = len(t.Steps)
	summary.IsPrimary = t.IsPrimary
	summary.Unreviewed = t.GeneratedBy != nil && len(t.ReviewedBy) == 0

	if t.Tags != nil {
		summary.Tags = t.Tags
	}

	for i := range t.Repos {
		summary.Repos = append(summary.Repos, t.Repos[i].Name)
	}

	return summary, nil
}

// OpenTour loads a tour by the path ListTours gave for it.
func (s *Service) OpenTour(ctx context.Context, path string) (*TourView, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValue(tourKey, path)

	if err := s.known(ctx, path); err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "opening tour")
	}

	t, diags, err := s.svc(path).Store.Load(ctx, path)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "loading tour")
	}

	if t == nil {
		message := "the file is not a tour"
		if len(diags) > 0 {
			message = diags[0].Message
		}

		return nil, observability.PrepareAndLogError(fmt.Errorf("%w: %s", ErrTourUnreadable, message), logger, span, "opening tour")
	}

	s.mu.Lock()
	workingTree := s.workingTree
	s.mu.Unlock()

	view := &TourView{
		Tour: t, Diagnostics: diags, Steps: make([]StepSummary, len(t.Steps)), Vars: s.vars(t),
		Repos: make([]walk.RepoState, 0, len(t.Repos)), WorkingTree: workingTree,
		FlagStatus: flagCards(ctx, s.svc(path)), GrafanaStatus: grafanaCards(ctx, s.svc(path)),
	}

	if m := s.svc(path).Walker.Map(ctx, t); m != nil {
		view.Map, view.MapProblem = m.Source, m.Detail
	}

	for i := range t.Repos {
		state, repoErr := s.svc(path).Walker.Repo(ctx, t, t.Repos[i].Name)
		if repoErr != nil {
			return nil, observability.PrepareAndLogError(repoErr, logger, span, "inspecting repo %s", t.Repos[i].Name)
		}

		view.Repos = append(view.Repos, *state)
	}

	if view.Diagnostics == nil {
		view.Diagnostics = []diag.Diagnostic{}
	}

	steps := make([]*walk.Step, len(t.Steps))

	for i := range t.Steps {
		step, stepErr := s.svc(path).Walker.Step(ctx, t, i)
		if stepErr != nil {
			return nil, observability.PrepareAndLogError(stepErr, logger, span, "resolving step %d", i)
		}

		steps[i] = step
		view.Steps[i] = StepSummary{Kind: step.Kind, Status: statusOf(step)}
	}

	problem := reviewProblem(t, steps, view.Repos, workingTree)

	name := ""
	if git := s.svc(path).Git; git != nil && t.IsDocent() {
		// Asked where the tour file lives, since that is the repo the review
		// will be committed to.
		name = git.UserName(ctx, filepath.Dir(t.Path))
	}

	s.mu.Lock()
	s.open[path] = t
	view.Review = s.track(t, problem, name)
	s.mu.Unlock()

	logger.WithValue("steps", len(t.Steps)).Info("opened tour")

	return view, nil
}

// Step resolves one step of a tour OpenTour has loaded. It answers from that
// load, so the indices the frontend holds stay meaningful until it reopens.
func (s *Service) Step(ctx context.Context, path string, index int) (*StepView, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, stepKey: index})

	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return nil, observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "resolving step")
	}

	step, err := s.svc(path).Walker.Step(ctx, t, index)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "resolving step")
	}

	view := &StepView{
		Index:        index,
		Kind:         step.Kind,
		Path:         step.Path,
		Readme:       step.Readme,
		Body:         step.Body,
		BodyProblem:  step.BodyDetail,
		Repo:         step.Repo,
		CloneCommand: shellJoin(step.CloneCommand),
		Entries:      step.Entries,
		Links:        step.Links,
		Location: anchor.Location{
			Status:  statusOf(step),
			Problem: step.Problem,
			Detail:  step.Detail,
		},
	}

	if view.Entries == nil {
		view.Entries = []gitsrc.Entry{}
	}

	if view.Links == nil {
		view.Links = []links.Card{}
	}

	view.Ref = step.Ref
	view.Permalink = s.permalink(ctx, t, step)

	if step.Anchor != nil {
		view.Location = step.Anchor.Location
		view.Then = step.Anchor.Then
		view.Removed = step.Anchor.Removed
		view.Content, view.Unavailable = showable(step.Anchor.Content)
	}

	view.Anchors = make([]AnchorView, 0, len(step.Extras))

	for i := range step.Extras {
		code := step.Extras[i].Code
		extra := AnchorView{
			Label:        step.Extras[i].Label,
			Repo:         code.Repo,
			Path:         code.Path,
			Ref:          code.Ref,
			Location:     code.Anchor.Location,
			Then:         code.Anchor.Then,
			Removed:      code.Anchor.Removed,
			Permalink:    s.permalink(ctx, t, code),
			CloneCommand: shellJoin(code.CloneCommand),
		}
		extra.Content, extra.Unavailable = showable(code.Anchor.Content)
		view.Anchors = append(view.Anchors, extra)
	}

	return view, nil
}

// showable turns a file's bytes into text for the code pane, or says why
// they can't be shown.
func showable(content []byte) (text, unavailable string) {
	switch {
	case content == nil:
		return "", ""
	case len(content) > maxFileSize:
		return "", fmt.Sprintf("This file is %d MB, too large to show.", len(content)>>20)
	case bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content):
		return "", "This is a binary file."
	default:
		return string(content), ""
	}
}

func statusOf(step *walk.Step) anchor.Status {
	return stamp.StatusOf(step)
}

// vars lists a tour's link variables with their effective values.
func (s *Service) vars(t *tour.Tour) []VarView {
	views := make([]VarView, 0, len(t.Vars))

	for i := range t.Vars {
		v := &t.Vars[i]
		value, source, _ := s.svc(t.Path).Vars.Lookup(v.Name, t.Vars)

		choices := v.Choices
		if choices == nil {
			choices = []string{}
		}

		views = append(views, VarView{
			Name:        v.Name,
			Description: v.Description,
			Value:       value,
			Source:      source,
			Choices:     choices,
			Locked:      source == links.SourceFlag,
		})
	}

	return views
}

// SetVar records the value picked in the app for one of an open tour's link
// variables, and returns the variables as they now stand. An empty value
// clears the pick.
func (s *Service) SetVar(ctx context.Context, path, name, value string) ([]VarView, error) {
	_, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, "var": name})

	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return nil, observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "setting variable")
	}

	var defined *tour.Var

	for i := range t.Vars {
		if t.Vars[i].Name == name {
			defined = &t.Vars[i]
		}
	}

	switch {
	case defined == nil:
		return nil, observability.PrepareAndLogError(fmt.Errorf("variable %q: %w", name, ErrBadVariable), logger, span, "setting variable")
	case value != "" && len(defined.Choices) > 0 && !slices.Contains(defined.Choices, value):
		return nil, observability.PrepareAndLogError(fmt.Errorf("%q for %q: %w", value, name, ErrBadVariable), logger, span, "setting variable")
	}

	s.svc(path).Vars.Pick(name, value)

	return s.vars(t), nil
}

// Editors lists the editors installed right now.
func (s *Service) Editors(ctx context.Context) []editor.Editor {
	if found := s.launcher.Detect(ctx); found != nil {
		return found
	}

	return []editor.Editor{}
}

// OpenInEditor opens a file step of an open tour in an editor, at the line its
// anchor resolved to. extra picks one of the step's extra anchors, or -1 for
// its own file. editorID picks one from Editors; empty means whatever the
// reader's rules and default say. The frontend names a step, never a path.
func (s *Service) OpenInEditor(ctx context.Context, path string, index, extra int, editorID string) (*editor.Result, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, stepKey: index})

	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return nil, observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "opening in editor")
	}

	step, err := s.svc(path).Walker.Step(ctx, t, index)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "resolving step")
	}

	// extra picks one of the step's extra anchors; -1 means the step's own file.
	if extra >= 0 {
		if extra >= len(step.Extras) {
			return nil, observability.PrepareAndLogError(ErrNotAFile, logger, span, "opening in editor")
		}

		step = step.Extras[extra].Code
	}

	if step.Kind != walk.KindFile || step.Anchor == nil || step.Anchor.Content == nil {
		return nil, observability.PrepareAndLogError(ErrNotAFile, logger, span, "opening in editor")
	}

	abs, _, err := gitsrc.Confine(step.Root, step.Path)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "locating file")
	}

	location := step.Anchor.Location.Range

	result, err := s.launcherFor(path).Open(ctx, &editor.Target{
		Path: abs, Line: location.StartLine, Col: location.StartCol, Repo: step.Repo, RelPath: step.Path,
	}, editorID)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "opening in editor")
	}

	return result, nil
}

// shellJoin renders an argv as one line that is safe to paste into a shell.
func shellJoin(argv []string) string {
	quoted := make([]string, len(argv))

	for i, arg := range argv {
		if arg != "" && !strings.ContainsFunc(arg, func(r rune) bool {
			return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@%+=:,./-_~", r)
		}) {
			quoted[i] = arg
			continue
		}

		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}

	return strings.Join(quoted, " ")
}

// permalink builds the GitHub link for a step's anchored lines, at the commit
// being read (HEAD when reading the working tree).
func (s *Service) permalink(ctx context.Context, t *tour.Tour, step *walk.Step) string {
	if s.svc(t.Path).Git == nil || (step.Kind != walk.KindFile && step.Kind != walk.KindDirectory) || step.Path == "" {
		return ""
	}

	if step.Anchor != nil && step.Anchor.Content == nil {
		return ""
	}

	_, prefix, err := s.svc(t.Path).Git.Locate(ctx, step.Root)
	if err != nil {
		return ""
	}

	remote := s.svc(t.Path).Git.Origin(ctx, step.Root)

	for i := range t.Repos {
		if t.Repos[i].Name == step.Repo {
			remote = t.Repos[i].Remote
		}
	}

	sha := ""
	if step.Ref != nil {
		sha = step.Ref.Commit
	}

	if sha == "" {
		if sha, err = s.svc(t.Path).Git.Commit(ctx, step.Root, "HEAD"); err != nil {
			return ""
		}
	}

	start, end := 0, 0
	if step.Anchor != nil {
		start, end = step.Anchor.Location.Range.StartLine, step.Anchor.Location.Range.EndLine
	}

	return links.Permalink(remote, sha, prefix+step.Path, start, end)
}

// SetWorkingTree switches between reading code at each repo's ref and reading
// it as it is on disk, uncommitted changes included.
func (s *Service) SetWorkingTree(on bool) {
	s.mu.Lock()
	s.workingTree = on
	// What was read one way wasn't read the other.
	s.progress = map[string]*progress{}
	folders := slices.Clone(s.folders)
	s.mu.Unlock()

	for _, f := range folders {
		f.core.Walker.SetWorkingTree(on)
	}

	s.logger.WithValue("working_tree", on).Info("switched what is read")
}

// repoState finds one of an open tour's repos.
func (s *Service) repoState(ctx context.Context, path, name string) (*walk.RepoState, error) {
	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("%q is not open: %w", path, ErrUnknownTour)
	}

	state, err := s.svc(path).Walker.Repo(ctx, t, name)
	if err != nil {
		return nil, err
	}

	return state, nil
}

// Fetch runs `git fetch` in one of an open tour's repos. The frontend calls
// it only after the reader has said yes: it is one of the two things Docent
// ever does to a repo.
func (s *Service) Fetch(ctx context.Context, path, repo string) error {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, "repo": repo})

	state, err := s.repoState(ctx, path, repo)
	if err != nil {
		return observability.PrepareAndLogError(err, logger, span, "fetching")
	}

	if !state.Found {
		return observability.PrepareAndLogError(fmt.Errorf("repo %q: %w", repo, walk.ErrNoSuchRepo), logger, span, "fetching")
	}

	if err = s.svc(path).Git.Fetch(ctx, state.Root); err != nil {
		return observability.PrepareAndLogError(err, logger, span, "fetching")
	}

	s.svc(path).Walker.Reset()
	logger.Info("fetched repo")

	return nil
}

// Clone clones one of an open tour's missing repos to where the clone command
// shown to the reader says. Like Fetch, it runs only on the reader's say-so.
func (s *Service) Clone(ctx context.Context, path, repo string) error {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, "repo": repo})

	state, err := s.repoState(ctx, path, repo)
	if err != nil {
		return observability.PrepareAndLogError(err, logger, span, "cloning")
	}

	// The remote comes from the tour, which is untrusted, and git will run a
	// program for some kinds of "remote". Only plain network URLs get through.
	if state.Found || len(state.CloneCommand) != 4 || !cloneable(state.Remote) {
		return observability.PrepareAndLogError(fmt.Errorf("repo %q: %w", repo, ErrNotCloneable), logger, span, "cloning")
	}

	if err = s.svc(path).Git.Clone(ctx, state.Remote, state.CloneCommand[3]); err != nil {
		return observability.PrepareAndLogError(err, logger, span, "cloning")
	}

	s.svc(path).Walker.Reset()
	logger.WithValue("dest", state.CloneCommand[3]).Info("cloned repo")

	return nil
}

// cloneable reports whether a remote is an https or ssh git URL, in URL or
// scp-like form, and nothing else: no local paths, no transport helpers.
func cloneable(remote string) bool {
	if strings.ContainsAny(remote, " \t\n") {
		return false
	}

	if strings.HasPrefix(remote, "https://") || strings.HasPrefix(remote, "ssh://") {
		return true
	}

	user, rest, ok := strings.Cut(remote, "@")
	if !ok {
		return false
	}

	host, repoPath, ok := strings.Cut(rest, ":")

	return ok && isUser(user) && isHost(host) && repoPath != "" && !strings.HasPrefix(repoPath, "-")
}

func isUser(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._", r)
	})
}

func isHost(s string) bool {
	return s != "" && !strings.HasPrefix(s, "-") && !strings.ContainsFunc(s, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-", r)
	})
}

// ExpandLinks turns the links written in a docent-links fence into cards,
// filling in variables the same way a step's own `links` are. The frontend
// hands over the fence body as written; nothing in it is trusted.
func (s *Service) ExpandLinks(ctx context.Context, path, body string) ([]links.Card, error) {
	_, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValue(tourKey, path)

	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return nil, observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "expanding links")
	}

	fenced, err := validate.FencedLinks(body)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "reading links")
	}

	cards := make([]links.Card, 0, len(fenced))
	for i := range fenced {
		cards = append(cards, s.svc(path).Vars.Expand(&fenced[i], t.Vars))
	}

	return cards, nil
}

// FlagStatus reads a feature flag's live status for a `flag` link card.
// The frontend hands over the card's two keys and nothing else: where the
// request goes and what it carries come from the reader's own configuration,
// never from the tour. Not knowing is an answer (a state), not an error.
func (s *Service) FlagStatus(ctx context.Context, path, flag, project string, fresh bool) (flags.Status, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, "flag": flag})

	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return flags.Status{}, observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "reading flag status")
	}

	svc := s.svc(path)
	configured := svc.Config.LaunchDarkly()

	// Having a token is what turns the integration on. Without one nothing
	// is asked: the card says how to give it one if LaunchDarkly was
	// configured, and is a plain link if nobody set anything up. A store
	// that can't be read is the provider's to report.
	if token, _, err := svc.LaunchDarklyToken(ctx); err == nil && token == "" {
		if !configured.Configured() {
			return flags.Empty(flags.StateDisabled, ""), nil
		}

		return flags.NoToken(), nil
	}

	settings := &flags.Settings{
		Project:      configured.Project,
		Environment:  svc.Vars.Fill(configured.Environment, t.Vars),
		Environments: configured.Environments,
	}

	request, problem := settings.Request(project, flag)
	if problem != "" {
		return flags.Empty(flags.StateUnavailable, problem), nil
	}

	request.Fresh = fresh

	return svc.Flags.Status(ctx, request), nil
}

// GrafanaStatus reads what a `grafana` link card is about: an alert rule's
// state, or whether a dashboard still exists. The frontend hands over which
// of the two and its UID, and nothing else: where the request goes and what
// it carries come from the reader's own configuration, never from the tour.
// Not knowing is an answer (a state), not an error.
func (s *Service) GrafanaStatus(ctx context.Context, path, kind, uid string, fresh bool) (grafana.Status, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, "kind": kind, "uid": uid})

	s.mu.Lock()
	_, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return grafana.Status{}, observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "reading grafana status")
	}

	svc := s.svc(path)

	// Having a token is what turns the integration on. Without one nothing
	// is asked: the card says how to give it one if a host was configured,
	// and is a plain link if nobody set anything up. A store that can't be
	// read is the provider's to report.
	if token, _, err := svc.GrafanaToken(ctx); err == nil && token == "" {
		if svc.GrafanaHost() == "" {
			return grafana.Empty(kind, grafana.StateDisabled, ""), nil
		}

		return grafana.NoToken(kind), nil
	}

	return svc.Grafana.Status(ctx, &grafana.Request{Kind: kind, UID: uid, Fresh: fresh}), nil
}

// grafanaCards reports whether a folder's grafana cards have anything to say
// beyond their link: the reader gave Grafana a token, or a host and has yet
// to. A credential store that can't be read counts, so the card can say so.
func grafanaCards(ctx context.Context, svc *core.Core) bool {
	if svc.GrafanaHost() != "" {
		return true
	}

	token, _, err := svc.GrafanaToken(ctx)

	return err != nil || token != ""
}

// flagCards reports whether a folder's flag cards have anything to say: the
// reader gave LaunchDarkly a token, or configured it and has yet to. A
// credential store that can't be read counts, so the card can say so.
func flagCards(ctx context.Context, svc *core.Core) bool {
	if configured := svc.Config.LaunchDarkly(); configured.Configured() {
		return true
	}

	token, _, err := svc.LaunchDarklyToken(ctx)

	return err != nil || token != ""
}

// browseRoot finds where a step's code (or one of its extra anchors') is read
// from, for the file-tree drawer.
func (s *Service) browseRoot(ctx context.Context, path string, index, extra int) (*walk.Step, error) {
	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("%q is not open: %w", path, ErrUnknownTour)
	}

	step, err := s.svc(path).Walker.Step(ctx, t, index)
	if err != nil {
		return nil, err
	}

	if extra >= 0 {
		if extra >= len(step.Extras) {
			return nil, ErrNotAFile
		}

		step = step.Extras[extra].Code
	}

	// A step whose repo or ref is missing has nothing to browse.
	if step.Ref == nil || (step.Kind != walk.KindFile && step.Kind != walk.KindDirectory) {
		return nil, ErrNotAFile
	}

	return step, nil
}

// Browse lists a directory of the repo a step's code is in, at the ref the
// step is read at. dir is relative to that repo's root; "" is the root.
func (s *Service) Browse(ctx context.Context, path string, index, extra int, dir string) ([]gitsrc.Entry, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, stepKey: index, "dir": dir})

	step, err := s.browseRoot(ctx, path, index, extra)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "browsing")
	}

	entries, err := s.svc(path).Source.ReadDir(ctx, step.Root, step.Ref.Commit, dir)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "listing directory")
	}

	if entries == nil {
		entries = []gitsrc.Entry{}
	}

	return entries, nil
}

// BrowseFile reads a file of the repo a step's code is in, at the ref the
// step is read at.
func (s *Service) BrowseFile(ctx context.Context, path string, index, extra int, file string) (*FileView, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, stepKey: index, "file": file})

	step, err := s.browseRoot(ctx, path, index, extra)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "browsing")
	}

	content, err := s.svc(path).Source.ReadFile(ctx, step.Root, step.Ref.Commit, file)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "reading file")
	}

	view := &FileView{Path: file}
	view.Content, view.Unavailable = showable(content)

	return view, nil
}
