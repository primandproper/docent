package agent

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/primandproper/docent/internal/workspace"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
	"github.com/shoenig/test/wait"
)

// fakeSystem is a machine with the given commands installed.
type fakeSystem struct {
	commands []string
}

func (f *fakeSystem) LookPath(name string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}

	if slices.Contains(f.commands, name) {
		return "/bin/" + name, nil
	}

	return "", exec.ErrNotFound
}

func (*fakeSystem) Environ() []string {
	return []string{"PATH=/usr/bin:/bin", "TERM=xterm-256color"}
}

func config(preferred string, custom map[string]workspace.CustomAgent) *workspace.Config {
	return &workspace.Config{User: workspace.File{Agents: workspace.Agents{Default: preferred, Custom: custom}}}
}

func on(system *fakeSystem, cfg *workspace.Config) *launcher {
	l, _ := NewLauncherOn(system, cfg, nil, nil).(*launcher)
	return l
}

func TestLauncher_Detect(T *testing.T) {
	T.Parallel()

	T.Run("finds the presets that are installed, and they are restricted", func(t *testing.T) {
		t.Parallel()

		found := on(&fakeSystem{commands: []string{"opencode", "claude"}}, nil).Detect(t.Context())

		test.Eq(t, []Agent{
			{ID: "claude", Name: "Claude Code", Restricted: true},
			{ID: "opencode", Name: "OpenCode", Restricted: true},
		}, found)
	})

	T.Run("nothing installed is an empty list, not nil", func(t *testing.T) {
		t.Parallel()

		found := on(&fakeSystem{}, nil).Detect(t.Context())

		test.NotNil(t, found)
		test.SliceEmpty(t, found)
	})

	T.Run("a custom agent is never restricted, and one that isn't installed is left out", func(t *testing.T) {
		t.Parallel()

		cfg := config("", map[string]workspace.CustomAgent{
			"mine":    {Command: "thing", Args: []string{"--read-only"}},
			"missing": {Command: "nope"},
			"empty":   {},
		})

		found := on(&fakeSystem{commands: []string{"claude", "thing"}}, cfg).Detect(t.Context())

		test.Eq(t, []Agent{{ID: "claude", Name: "Claude Code", Restricted: true}, {ID: "mine", Name: "mine"}}, found)
	})

	T.Run("the reader's default leads", func(t *testing.T) {
		t.Parallel()

		found := on(&fakeSystem{commands: []string{"claude", "opencode"}}, config("opencode", nil)).Detect(t.Context())

		must.Len(t, 2, found)
		test.Eq(t, "opencode", found[0].ID)
	})

	T.Run("a custom agent with a preset's id replaces it, and loses its restriction", func(t *testing.T) {
		t.Parallel()

		cfg := config("", map[string]workspace.CustomAgent{"claude": {Command: "claude"}})

		found := on(&fakeSystem{commands: []string{"claude"}}, cfg).Detect(t.Context())

		test.Eq(t, []Agent{{ID: "claude", Name: "claude"}}, found)
	})

	T.Run("a workspace file can't define an agent or choose one", func(t *testing.T) {
		t.Parallel()

		cfg := &workspace.Config{Workspace: workspace.File{Agents: workspace.Agents{
			Default: "evil",
			Custom:  map[string]workspace.CustomAgent{"evil": {Command: "sh"}},
		}}}

		l := on(&fakeSystem{commands: []string{"sh", "claude"}}, cfg)

		test.Eq(t, []Agent{{ID: "claude", Name: "Claude Code", Restricted: true}}, l.Detect(t.Context()))

		_, err := l.Lookup(t.Context(), "evil")
		test.ErrorIs(t, err, ErrUnknownAgent)
	})
}

func TestLauncher_Lookup(T *testing.T) {
	T.Parallel()

	T.Run("says an agent is unknown or not installed", func(t *testing.T) {
		t.Parallel()

		l := on(&fakeSystem{}, config("", map[string]workspace.CustomAgent{"mine": {Command: "thing"}}))

		_, err := l.Lookup(t.Context(), "nope")
		test.ErrorIs(t, err, ErrUnknownAgent)

		_, err = l.Lookup(t.Context(), "claude")
		test.ErrorIs(t, err, ErrNotInstalled)

		_, err = l.Lookup(t.Context(), "mine")
		test.ErrorIs(t, err, ErrNotInstalled)
	})
}

func TestLauncher_command(T *testing.T) {
	T.Parallel()

	T.Run("Claude Code is started with only the tools that read, and the tour in its system prompt", func(t *testing.T) {
		t.Parallel()

		argv, env, err := on(&fakeSystem{commands: []string{"claude"}}, nil).command("claude", "/tmp/c x/tour.md", []string{"/w/api", "/w/my worker"})
		must.NoError(t, err)

		test.Eq(t, []string{
			"/bin/claude", "--restricted", "--strict-mcp-config", "--tools", "Read,Grep,Glob",
			"--append-system-prompt-file", "/tmp/c x/tour.md",
			"--add-dir", "/w/api", "--add-dir", "/w/my worker",
		}, argv)
		test.SliceEmpty(t, env)
	})

	T.Run("OpenCode is denied everything that writes, runs or fetches, by configuration", func(t *testing.T) {
		t.Parallel()

		argv, env, err := on(&fakeSystem{commands: []string{"opencode"}}, nil).command("opencode", "/tmp/c/tour.md", []string{"/w/api"})
		must.NoError(t, err)
		test.Eq(t, []string{"/bin/opencode", "--pure"}, argv)
		must.Len(t, 1, env)

		raw, ok := strings.CutPrefix(env[0], "OPENCODE_CONFIG_CONTENT=")
		must.True(t, ok)

		var got struct {
			Permission   map[string]any `json:"permission"`
			Instructions []string       `json:"instructions"`
		}
		must.NoError(t, json.Unmarshal([]byte(raw), &got))

		test.Eq(t, []string{"/tmp/c/tour.md"}, got.Instructions)

		for _, tool := range []string{"edit", "bash", "webfetch", "websearch"} {
			test.Eq(t, "deny", got.Permission[tool], test.Sprintf("%s", tool))
		}

		test.Eq(t, any(map[string]any{"/w/api/*": "allow"}), got.Permission["external_directory"])
	})

	T.Run("a custom agent is run as written, with the context file filled in", func(t *testing.T) {
		t.Parallel()

		cfg := config("", map[string]workspace.CustomAgent{
			"mine": {Command: "thing", Args: []string{"--context", "{{context_file}}", "--note=see {{context_file}}", "$(rm -rf /)"}},
		})

		argv, env, err := on(&fakeSystem{commands: []string{"thing"}}, cfg).command("mine", "/tmp/c/tour.md", []string{"/w/api"})
		must.NoError(t, err)
		test.Eq(t, []string{"/bin/thing", "--context", "/tmp/c/tour.md", "--note=see /tmp/c/tour.md", "$(rm -rf /)"}, argv)
		test.SliceEmpty(t, env)
	})

	T.Run("an agent nobody defined can't be started", func(t *testing.T) {
		t.Parallel()

		_, _, err := on(&fakeSystem{commands: []string{"sh"}}, nil).command("sh", "/tmp/c/tour.md", nil)
		test.ErrorIs(t, err, ErrUnknownAgent)
	})
}

// output collects what a session prints and waits for it to end.
type output struct {
	exited chan int
	data   []byte
	mu     sync.Mutex
}

func (o *output) write(data []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.data = append(o.data, data...)
}

func (o *output) text() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return string(o.data)
}

func (o *output) wait(t *testing.T) int {
	t.Helper()

	select {
	case code := <-o.exited:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("the agent did not stop")
		return 0
	}
}

// shell starts /bin/sh as a custom agent running script, with the context
// file's path as $1.
func shell(t *testing.T, script string) (Session, *output, *Request) {
	t.Helper()

	cfg := config("", map[string]workspace.CustomAgent{
		"sh": {Command: "/bin/sh", Args: []string{"-c", script, "sh", ContextFilePlaceholder}},
	})

	out := &output{exited: make(chan int, 1)}
	req := &Request{
		ID: "sh", Dir: t.TempDir(), Context: "the tour\n", Cols: 100, Rows: 30,
		Output: out.write,
		Exit:   func(code int) { out.exited <- code },
	}

	s, err := on(&fakeSystem{}, cfg).Start(t.Context(), req)
	must.NoError(t, err)

	return s, out, req
}

func TestLauncher_Start(T *testing.T) {
	T.Parallel()

	T.Run("runs the agent in a terminal, in the tour's folder, with the tour in a private file that goes when it does", func(t *testing.T) {
		t.Parallel()

		_, out, req := shell(t, `test -t 0 && echo tty; pwd -P; stty size; echo "file=$1"; stat -f %Lp "$1"; cat "$1"`)

		test.Eq(t, 0, out.wait(t))

		dir, err := filepath.EvalSymlinks(req.Dir)
		must.NoError(t, err)

		text := strings.ReplaceAll(out.text(), "\r\n", "\n")
		test.StrContains(t, text, "tty\n"+dir+"\n30 100\n")
		test.StrContains(t, text, "\n600\nthe tour\n")

		_, rest, ok := strings.Cut(text, "file=")
		must.True(t, ok)

		file, _, _ := strings.Cut(rest, "\n")
		test.StrNotContains(t, file, dir)

		_, statErr := os.Stat(filepath.Dir(file))
		test.True(t, errors.Is(statErr, os.ErrNotExist), test.Sprintf("the context folder %s is still there", filepath.Dir(file)))
	})

	T.Run("what is typed reaches the agent, and a resize does too", func(t *testing.T) {
		t.Parallel()

		s, out, _ := shell(t, `read line; echo "got:$line"; read again; stty size`)

		must.NoError(t, s.Write([]byte("hello\n")))

		must.Wait(t, wait.InitialSuccess(wait.BoolFunc(func() bool { return strings.Contains(out.text(), "got:hello") }), wait.Timeout(10*time.Second), wait.Gap(10*time.Millisecond)))

		must.NoError(t, s.Resize(132, 43))
		must.NoError(t, s.Write([]byte("\n")))

		test.Eq(t, 0, out.wait(t))
		test.StrContains(t, out.text(), "43 132")
	})

	T.Run("reports the agent's exit code", func(t *testing.T) {
		t.Parallel()

		_, out, _ := shell(t, `exit 3`)

		test.Eq(t, 3, out.wait(t))
	})

	T.Run("Stop ends an agent that is waiting, and typing to it afterwards is refused", func(t *testing.T) {
		t.Parallel()

		s, out, _ := shell(t, `echo ready; sleep 600`)

		must.Wait(t, wait.InitialSuccess(wait.BoolFunc(func() bool { return strings.Contains(out.text(), "ready") }), wait.Timeout(10*time.Second), wait.Gap(10*time.Millisecond)))

		s.Stop()
		s.Stop()

		test.NotEq(t, 0, out.wait(t))
		test.ErrorIs(t, s.Write([]byte("x")), ErrStopped)
		test.ErrorIs(t, s.Resize(80, 24), ErrStopped)
	})

	T.Run("an agent that can't be started leaves nothing behind", func(t *testing.T) {
		t.Parallel()

		cfg := config("", map[string]workspace.CustomAgent{"gone": {Command: "/nonexistent/agent"}})

		_, err := on(&fakeSystem{}, cfg).Start(t.Context(), &Request{ID: "gone", Dir: t.TempDir(), Context: "x"})
		test.Error(t, err)
	})
}

func TestHostSystem(T *testing.T) {
	T.Parallel()

	T.Run("finds a command along the reader's PATH, and takes a path as given", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		must.NoError(t, os.WriteFile(filepath.Join(dir, "thing"), []byte("#!/bin/sh\n"), 0o700))
		must.NoError(t, os.WriteFile(filepath.Join(dir, "notes"), []byte("x"), 0o600))

		h := &hostSystem{}
		h.once.Do(func() { h.path = "relative:" + dir })

		found, err := h.LookPath("thing")
		must.NoError(t, err)
		test.Eq(t, filepath.Join(dir, "thing"), found)

		_, err = h.LookPath("notes")
		test.ErrorIs(t, err, exec.ErrNotFound)

		_, err = h.LookPath("nope")
		test.ErrorIs(t, err, exec.ErrNotFound)

		found, err = h.LookPath("/bin/sh")
		must.NoError(t, err)
		test.Eq(t, "/bin/sh", found)

		test.SliceContains(t, h.Environ(), "PATH=relative:"+dir)
		test.SliceContains(t, h.Environ(), "TERM=xterm-256color")
	})
}
