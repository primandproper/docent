// Package agent runs a terminal agent (Claude Code, OpenCode, or one of the
// reader's own) for the reader to discuss a tour with. It is the only place a
// long-lived process is started.
//
// Which agent, and what it is run with, is never a tour's to say: a built-in
// preset's command line is fixed here, and a custom agent's comes from the
// user config alone. A preset is started so that it can read and nothing
// else: an agent that is handed a stranger's tour must not be able to act on
// what the tour tells it. Docent can't promise that of a command it doesn't
// know, so a custom agent is reported as unrestricted.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/primandproper/docent/internal/workspace"

	"github.com/primandproper/primitives-go/v2/observability/logging"
	"github.com/primandproper/primitives-go/v2/observability/tracing"
)

const o11yName = "agent_launcher"

// ContextFilePlaceholder is what a custom agent's arguments name the context
// file by.
const ContextFilePlaceholder = "{{context_file}}"

const (
	// contextFileName is the file the tour is written to for the agent.
	contextFileName = "tour-context.md"
	// deny is how OpenCode's configuration refuses a tool.
	deny = "deny"
	// pathProbeTimeout bounds asking the reader's shell for its PATH.
	pathProbeTimeout = 5 * time.Second
)

var (
	// ErrUnknownAgent is returned for an id that is neither a preset nor one
	// of the reader's own.
	ErrUnknownAgent = errors.New("no such agent")
	// ErrNotInstalled is returned when an agent's command isn't on the PATH.
	ErrNotInstalled = errors.New("the agent is not installed")
)

type (
	// Agent is an agent Docent can start.
	Agent struct {
		_    struct{} `json:"-"`
		ID   string   `json:"id"`
		Name string   `json:"name"`
		// Restricted says Docent starts it able to read and nothing else. It
		// is false for every custom agent, whatever its arguments.
		Restricted bool `json:"restricted"`
	}

	// Request is what an agent is started for.
	Request struct {
		_ struct{}
		// Output is called with what the agent prints, in order. Exit is
		// called once, after the last Output, with its exit code.
		Output func(data []byte)
		Exit   func(code int)
		// ID is the agent to start, from Detect.
		ID string
		// Dir is the working directory: the folder the tour is in.
		Dir string
		// Context is the tour, as package briefing writes it.
		Context string
		// ReadDirs are the checkouts the tour's code is in, which the agent
		// may need to read beside Dir.
		ReadDirs []string
		Cols     int
		Rows     int
	}

	// Launcher finds installed agents and starts them.
	Launcher interface {
		// Detect lists the agents installed right now, the reader's default
		// first.
		Detect(ctx context.Context) []Agent
		// Lookup finds one of them by id.
		Lookup(ctx context.Context, id string) (Agent, error)
		// Start runs an agent in a terminal of its own.
		Start(ctx context.Context, req *Request) (Session, error)
	}

	// System is the launcher's view of the machine, replaceable in tests.
	System interface {
		// LookPath reports where a command is on the reader's PATH.
		LookPath(name string) (string, error)
		// Environ is the environment an agent is started with.
		Environ() []string
	}

	// preset is a built-in agent: how to find it, and the command line that
	// starts it read-only with the tour in hand.
	preset struct {
		_    struct{}
		args func(contextFile string, readDirs []string) []string
		env  func(contextFile string, readDirs []string) ([]string, error)
		id   string
		name string
		cli  string
	}

	launcher struct {
		_      struct{}
		system System
		config *workspace.Config
		logger logging.Logger
		tracer tracing.Tracer
	}

	hostSystem struct {
		_    struct{}
		path string
		once sync.Once
	}
)

// presetList is the built-in agents, in the order Detect reports them. Each
// one's read-only mode was checked against the harness itself. A harness is
// only added here once that can be done: until then it is a custom agent.
var presetList = []preset{
	{
		// --restricted drops the tools that run commands and fetch pages, and
		// ignores settings files, so no hook of the reader's or a repo's runs.
		// --tools then leaves only the ones that read. The tour goes in the
		// system prompt, so the agent never has to open a file to have it.
		id: "claude", name: "Claude Code", cli: "claude",
		args: func(contextFile string, readDirs []string) []string {
			args := []string{
				"--restricted", "--strict-mcp-config",
				"--tools", "Read,Grep,Glob",
				"--append-system-prompt-file", contextFile,
			}

			for _, dir := range readDirs {
				args = append(args, "--add-dir", dir)
			}

			return args
		},
	},
	{
		// OpenCode takes its permissions from configuration, and the
		// environment's outranks every file's. --pure leaves out plugins.
		id: "opencode", name: "OpenCode", cli: "opencode",
		args: func(string, []string) []string { return []string{"--pure"} },
		env: func(contextFile string, readDirs []string) ([]string, error) {
			outside := map[string]string{}
			for _, dir := range readDirs {
				outside[filepath.Join(dir, "*")] = "allow"
			}

			config, err := json.Marshal(map[string]any{
				"instructions": []string{contextFile},
				"permission": map[string]any{
					"edit":               deny,
					"bash":               deny,
					"webfetch":           deny,
					"websearch":          deny,
					"external_directory": outside,
				},
			})
			if err != nil {
				return nil, fmt.Errorf("writing OpenCode's configuration: %w", err)
			}

			return []string{"OPENCODE_CONFIG_CONTENT=" + string(config)}, nil
		},
	},
}

func presetByID(id string) (*preset, bool) {
	for i := range presetList {
		if presetList[i].id == id {
			return &presetList[i], true
		}
	}

	return nil, false
}

var (
	_ Launcher = (*launcher)(nil)
	_ System   = (*hostSystem)(nil)
)

// NewLauncher returns a Launcher for this machine.
func NewLauncher(config *workspace.Config, logger logging.Logger, tracerProvider tracing.Provider) Launcher {
	return NewLauncherOn(&hostSystem{}, config, logger, tracerProvider)
}

// NewLauncherOn returns a Launcher over a given System.
func NewLauncherOn(system System, config *workspace.Config, logger logging.Logger, tracerProvider tracing.Provider) Launcher {
	if config == nil {
		config = &workspace.Config{}
	}

	return &launcher{
		system: system,
		config: config,
		logger: logging.NewNamedLogger(logger, o11yName),
		tracer: tracing.NewNamedTracer(tracerProvider, o11yName),
	}
}

func (l *launcher) Detect(ctx context.Context) []Agent {
	_, span := l.tracer.StartSpan(ctx)
	defer span.End()

	found := []Agent{}

	for i := range presetList {
		if _, isCustom := l.config.CustomAgents()[presetList[i].id]; isCustom {
			continue
		}

		if _, err := l.system.LookPath(presetList[i].cli); err == nil {
			found = append(found, Agent{ID: presetList[i].id, Name: presetList[i].name, Restricted: true})
		}
	}

	custom := l.config.CustomAgents()

	ids := make([]string, 0, len(custom))
	for id := range custom {
		ids = append(ids, id)
	}

	slices.Sort(ids)

	for _, id := range ids {
		if custom[id].Command == "" {
			continue
		}

		if _, err := l.system.LookPath(custom[id].Command); err == nil {
			found = append(found, Agent{ID: id, Name: id})
		}
	}

	// The reader's default leads, wherever it was found.
	if preferred := l.config.DefaultAgent(); preferred != "" {
		slices.SortStableFunc(found, func(a, b Agent) int {
			switch {
			case a.ID == preferred && b.ID != preferred:
				return -1
			case b.ID == preferred && a.ID != preferred:
				return 1
			default:
				return 0
			}
		})
	}

	return found
}

func (l *launcher) Lookup(ctx context.Context, id string) (Agent, error) {
	if custom, ok := l.config.CustomAgents()[id]; ok {
		if custom.Command == "" {
			return Agent{}, fmt.Errorf("agent %q has no command: %w", id, ErrUnknownAgent)
		}

		if _, err := l.system.LookPath(custom.Command); err != nil {
			return Agent{}, fmt.Errorf("%s: %w", custom.Command, ErrNotInstalled)
		}

		return Agent{ID: id, Name: id}, nil
	}

	p, ok := presetByID(id)
	if !ok {
		return Agent{}, fmt.Errorf("%q: %w", id, ErrUnknownAgent)
	}

	if _, err := l.system.LookPath(p.cli); err != nil {
		return Agent{}, fmt.Errorf("%s: %w", p.name, ErrNotInstalled)
	}

	return Agent{ID: p.id, Name: p.name, Restricted: true}, nil
}

// command builds what starts an agent: its argv and the variables added to
// its environment. Nothing is ever passed through a shell.
func (l *launcher) command(id, contextFile string, readDirs []string) (argv, env []string, err error) {
	if custom, ok := l.config.CustomAgents()[id]; ok {
		if custom.Command == "" {
			return nil, nil, fmt.Errorf("agent %q has no command: %w", id, ErrUnknownAgent)
		}

		path, lookErr := l.system.LookPath(custom.Command)
		if lookErr != nil {
			return nil, nil, fmt.Errorf("%s: %w", custom.Command, ErrNotInstalled)
		}

		argv = append(argv, path)
		for _, arg := range custom.Args {
			argv = append(argv, strings.ReplaceAll(arg, ContextFilePlaceholder, contextFile))
		}

		return argv, nil, nil
	}

	p, ok := presetByID(id)
	if !ok {
		return nil, nil, fmt.Errorf("%q: %w", id, ErrUnknownAgent)
	}

	path, lookErr := l.system.LookPath(p.cli)
	if lookErr != nil {
		return nil, nil, fmt.Errorf("%s: %w", p.name, ErrNotInstalled)
	}

	argv = append([]string{path}, p.args(contextFile, readDirs)...)

	if p.env != nil {
		if env, err = p.env(contextFile, readDirs); err != nil {
			return nil, nil, err
		}
	}

	return argv, env, nil
}

func (l *launcher) Start(ctx context.Context, req *Request) (Session, error) {
	_, span := l.tracer.StartSpan(ctx)
	defer span.End()

	logger := l.logger.WithValues(map[string]any{"agent": req.ID, "dir": req.Dir})

	// The tour is handed over in a file of the app's own, outside any repo,
	// that only the reader can open. It goes when the agent does.
	dir, err := os.MkdirTemp("", "docent-agent-")
	if err != nil {
		return nil, fmt.Errorf("making a folder for the tour's context: %w", err)
	}

	cleanup := func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			logger.Error("removing the tour's context", removeErr)
		}
	}

	contextFile := filepath.Join(dir, contextFileName)
	if err = os.WriteFile(contextFile, []byte(req.Context), 0o600); err != nil {
		cleanup()
		return nil, fmt.Errorf("writing the tour's context: %w", err)
	}

	argv, env, err := l.command(req.ID, contextFile, req.ReadDirs)
	if err != nil {
		cleanup()
		return nil, err
	}

	s, err := startSession(argv, append(l.system.Environ(), env...), req, cleanup)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("starting %s: %w", filepath.Base(argv[0]), err)
	}

	logger.Info("agent started")

	return s, nil
}

// searchPath is the reader's PATH as their login shell has it. An app opened
// from Finder inherits launchd's, which has none of the places agents are
// installed to, so the shell is asked once. When it can't be, the usual places
// are added to what the app has.
func (h *hostSystem) searchPath() string {
	h.once.Do(func() {
		h.path = os.Getenv("PATH")

		if home, err := os.UserHomeDir(); err == nil {
			h.path = strings.Join([]string{
				h.path, filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"), "/opt/homebrew/bin", "/usr/local/bin",
			}, string(os.PathListSeparator))
		}

		shell := os.Getenv("SHELL")
		if shell == "" || !filepath.IsAbs(shell) {
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), pathProbeTimeout)
		defer cancel()

		// The markers keep whatever the reader's profile prints out of the answer.
		const marker = "__docent_path__"

		out, err := exec.CommandContext(ctx, shell, "-ilc", `printf '%s%s%s' `+marker+` "$PATH" `+marker).Output() //nolint:gosec // the reader's own login shell, with a fixed script
		if err != nil {
			return
		}

		if parts := strings.Split(string(out), marker); len(parts) >= 3 && parts[1] != "" {
			h.path = parts[1]
		}
	})

	return h.path
}

func (h *hostSystem) LookPath(name string) (string, error) {
	// A path is taken as given; a name is looked for along the reader's PATH.
	if strings.ContainsRune(name, filepath.Separator) {
		path, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("looking for %s: %w", name, err)
		}

		return path, nil
	}

	for _, dir := range filepath.SplitList(h.searchPath()) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}

		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}

	return "", fmt.Errorf("looking for %s: %w", name, exec.ErrNotFound)
}

func (h *hostSystem) Environ() []string {
	env := make([]string, 0, len(os.Environ())+3)

	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") && !strings.HasPrefix(kv, "TERM=") {
			env = append(env, kv)
		}
	}

	return append(env, "PATH="+h.searchPath(), "TERM=xterm-256color", "COLORTERM=truecolor")
}
