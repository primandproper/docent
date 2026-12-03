package app

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"

	"github.com/primandproper/docent/internal/agent"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

// fakeAgents stands in for the machine's agents: nothing is ever run.
type fakeAgents struct {
	started []*agent.Request
	live    []*fakeSession
	mu      sync.Mutex
}

type fakeSession struct {
	req     *agent.Request
	typed   []string
	sizes   [][2]int
	mu      sync.Mutex
	stopped bool
}

var known = []agent.Agent{
	{ID: "claude", Name: "Claude Code", Restricted: true},
	{ID: "mine", Name: "mine"},
}

func (f *fakeAgents) Detect(context.Context) []agent.Agent { return known }

func (f *fakeAgents) Lookup(_ context.Context, id string) (agent.Agent, error) {
	for i := range known {
		if known[i].ID == id {
			return known[i], nil
		}
	}

	return agent.Agent{}, agent.ErrUnknownAgent
}

func (f *fakeAgents) Start(_ context.Context, req *agent.Request) (agent.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := &fakeSession{req: req}
	f.started = append(f.started, req)
	f.live = append(f.live, s)

	return s, nil
}

func (s *fakeSession) Write(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.typed = append(s.typed, string(data))

	return nil
}

func (s *fakeSession) Resize(cols, rows int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.sizes = append(s.sizes, [2]int{cols, rows})

	return nil
}

func (s *fakeSession) Stop() {
	s.mu.Lock()
	already := s.stopped
	s.stopped = true
	s.mu.Unlock()

	if !already {
		s.req.Exit(-1)
	}
}

// emitted records what the service sent the frontend.
type emitted struct {
	events []any
	asked  []string
	mu     sync.Mutex
	agree  bool
}

func (e *emitted) host() *Host {
	return &Host{
		Emit: func(_ string, data any) {
			e.mu.Lock()
			defer e.mu.Unlock()

			e.events = append(e.events, data)
		},
		Confirm: func(title, _, _ string) bool {
			e.mu.Lock()
			defer e.mu.Unlock()

			e.asked = append(e.asked, title)

			return e.agree
		},
	}
}

// agentService is a service with the draft tour open and agents to start.
func agentService(t *testing.T, agree bool) (*Service, *fakeAgents, *emitted) {
	t.Helper()

	service, _ := newServiceWith(fixedRepos{root: "/checkouts/api"})
	agents, sent := &fakeAgents{}, &emitted{agree: agree}

	service.setAgents(agents)
	service.setHost(sent.host())

	_, err := service.ListTours(t.Context())
	must.NoError(t, err)

	_, err = service.OpenTour(t.Context(), draftTour)
	must.NoError(t, err)

	return service, agents, sent
}

func TestService_Context(T *testing.T) {
	T.Parallel()

	T.Run("writes an open tour out as the document docent context prints", func(t *testing.T) {
		t.Parallel()

		service, _, _ := agentService(t, false)

		document, err := service.Context(t.Context(), draftTour)
		must.NoError(t, err)
		test.StrContains(t, document, "# A Docent tour, as context\n")
		test.StrContains(t, document, "> title: Draft\n")
		test.StrContains(t, document, "> # One\n")
		test.StrContains(t, document, "> 1 | package items\n")
	})

	T.Run("refuses a tour that isn't open", func(t *testing.T) {
		t.Parallel()

		service, _, _ := agentService(t, false)

		_, err := service.Context(t.Context(), mainTour)
		test.ErrorIs(t, err, ErrUnknownTour)

		_, err = service.Context(t.Context(), "/etc/passwd")
		test.ErrorIs(t, err, ErrUnknownTour)
	})
}

func TestService_StartAgent(T *testing.T) {
	T.Parallel()

	T.Run("starts a restricted agent in the tour's folder with the tour as context, without asking", func(t *testing.T) {
		t.Parallel()

		service, agents, sent := agentService(t, false)

		session, err := service.StartAgent(t.Context(), draftTour, "claude", 120, 40)
		must.NoError(t, err)
		test.Eq(t, "claude", session.Agent.ID)
		test.True(t, session.Agent.Restricted)

		must.Len(t, 1, agents.started)
		req := agents.started[0]
		test.Eq(t, "claude", req.ID)
		test.Eq(t, "/r", req.Dir)
		test.Eq(t, []string{"/checkouts/api"}, req.ReadDirs)
		test.Eq(t, 120, req.Cols)
		test.Eq(t, 40, req.Rows)
		test.StrContains(t, req.Context, "> title: Draft\n")
		test.SliceEmpty(t, sent.asked)
	})

	T.Run("what the agent prints and its exit reach the frontend, named by session", func(t *testing.T) {
		t.Parallel()

		service, agents, sent := agentService(t, false)

		session, err := service.StartAgent(t.Context(), draftTour, "claude", 80, 24)
		must.NoError(t, err)

		agents.started[0].Output([]byte("h\xc3"))
		agents.started[0].Exit(2)

		must.Len(t, 2, sent.events)
		test.Eq(t, any(AgentOutput{ID: session.ID, Data: base64.StdEncoding.EncodeToString([]byte("h\xc3"))}), sent.events[0])
		test.Eq(t, any(AgentExit{ID: session.ID, Code: 2}), sent.events[1])

		// It has gone, so there is nothing to type to.
		test.ErrorIs(t, service.WriteAgent(session.ID, "x"), ErrNoSuchSession)
	})

	T.Run("types to and resizes the running agent, and no other", func(t *testing.T) {
		t.Parallel()

		service, agents, _ := agentService(t, false)

		session, err := service.StartAgent(t.Context(), draftTour, "claude", 80, 24)
		must.NoError(t, err)

		must.NoError(t, service.WriteAgent(session.ID, "hello"))
		must.NoError(t, service.ResizeAgent(session.ID, 100, 30))
		test.Eq(t, []string{"hello"}, agents.live[0].typed)
		test.Eq(t, [][2]int{{100, 30}}, agents.live[0].sizes)

		test.ErrorIs(t, service.WriteAgent("nope", "x"), ErrNoSuchSession)
		test.ErrorIs(t, service.ResizeAgent("nope", 1, 1), ErrNoSuchSession)
		test.ErrorIs(t, service.WriteAgent(session.ID, strings.Repeat("x", maxAgentInput+1)), ErrTooMuchInput)
	})

	T.Run("starting another ends the one that was running", func(t *testing.T) {
		t.Parallel()

		service, agents, _ := agentService(t, false)

		first, err := service.StartAgent(t.Context(), draftTour, "claude", 80, 24)
		must.NoError(t, err)

		second, err := service.StartAgent(t.Context(), draftTour, "claude", 80, 24)
		must.NoError(t, err)

		test.NotEq(t, first.ID, second.ID)
		test.True(t, agents.live[0].stopped)
		test.False(t, agents.live[1].stopped)
		test.ErrorIs(t, service.WriteAgent(first.ID, "x"), ErrNoSuchSession)

		service.StopAgent()
		test.True(t, agents.live[1].stopped)
	})

	T.Run("an unrestricted agent is only started once the reader agrees, and is asked about once", func(t *testing.T) {
		t.Parallel()

		service, agents, sent := agentService(t, false)

		_, err := service.StartAgent(t.Context(), draftTour, "mine", 80, 24)
		test.ErrorIs(t, err, ErrAgentDeclined)
		test.SliceEmpty(t, agents.started)
		test.Eq(t, []string{"Start mine?"}, sent.asked)

		sent.mu.Lock()
		sent.agree = true
		sent.mu.Unlock()

		_, err = service.StartAgent(t.Context(), draftTour, "mine", 80, 24)
		must.NoError(t, err)

		_, err = service.StartAgent(t.Context(), draftTour, "mine", 80, 24)
		must.NoError(t, err)

		test.Len(t, 2, agents.started)
		test.Len(t, 2, sent.asked)
	})

	T.Run("with no dialog to ask in, an unrestricted agent is refused", func(t *testing.T) {
		t.Parallel()

		service, agents, sent := agentService(t, true)

		host := sent.host()
		host.Confirm = nil
		service.setHost(host)

		_, err := service.StartAgent(t.Context(), draftTour, "mine", 80, 24)
		test.ErrorIs(t, err, ErrAgentDeclined)
		test.SliceEmpty(t, agents.started)
	})

	T.Run("refuses an agent it doesn't know and a tour that isn't open", func(t *testing.T) {
		t.Parallel()

		service, agents, _ := agentService(t, true)

		_, err := service.StartAgent(t.Context(), draftTour, "/bin/sh", 80, 24)
		test.ErrorIs(t, err, agent.ErrUnknownAgent)

		_, err = service.StartAgent(t.Context(), mainTour, "claude", 80, 24)
		test.ErrorIs(t, err, ErrUnknownTour)

		_, err = service.StartAgent(t.Context(), "/etc/passwd", "claude", 80, 24)
		test.ErrorIs(t, err, ErrUnknownTour)

		test.SliceEmpty(t, agents.started)
	})

	T.Run("with no desktop shell there is nothing to start an agent in", func(t *testing.T) {
		t.Parallel()

		service, _ := newServiceWith(nil)

		_, err := service.ListTours(t.Context())
		must.NoError(t, err)

		_, err = service.OpenTour(t.Context(), draftTour)
		must.NoError(t, err)

		_, err = service.StartAgent(t.Context(), draftTour, "claude", 80, 24)
		test.ErrorIs(t, err, ErrNoAgents)
		test.SliceEmpty(t, service.Agents(t.Context()))
	})
}
