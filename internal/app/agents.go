package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"

	"github.com/primandproper/docent/internal/agent"
	"github.com/primandproper/docent/internal/briefing"

	"github.com/primandproper/primitives-go/v2/observability"
)

// AgentOutputEvent carries what a running agent prints to the frontend, as an
// AgentOutput.
const AgentOutputEvent = "docent:agent-output"

// AgentExitEvent tells the frontend an agent has stopped, as an AgentExit.
const AgentExitEvent = "docent:agent-exit"

// maxAgentInput bounds one call's worth of typing. A paste is the largest
// thing a terminal sends at once.
const maxAgentInput = 1 << 20

var (
	// ErrNoAgents is returned when there is no desktop shell to run an agent in.
	ErrNoAgents = errors.New("an agent can't be started here")
	// ErrNoSuchSession is returned for input to an agent that isn't running.
	ErrNoSuchSession = errors.New("that agent isn't running")
	// ErrAgentDeclined is returned when the reader said no to an agent Docent
	// doesn't restrict.
	ErrAgentDeclined = errors.New("the agent was not started")
	// ErrTooMuchInput is returned for more typing than a terminal sends at once.
	ErrTooMuchInput = errors.New("too much to type at once")
)

type (
	// AgentSession is an agent that has been started.
	AgentSession struct {
		_ struct{} `json:"-"`
		// ID names the session in every later call and event.
		ID    string      `json:"id"`
		Agent agent.Agent `json:"agent"`
	}

	// AgentOutput is the payload of AgentOutputEvent.
	AgentOutput struct {
		_  struct{} `json:"-"`
		ID string   `json:"id"`
		// Data is what the agent printed, base64-encoded: a terminal's
		// output is bytes, and may stop halfway through a character.
		Data string `json:"data"`
	}

	// AgentExit is the payload of AgentExitEvent.
	AgentExit struct {
		_    struct{} `json:"-"`
		ID   string   `json:"id"`
		Code int      `json:"code"`
	}

	// running is the one agent session the app has.
	running struct {
		_       struct{}
		session agent.Session
		id      string
	}
)

// setAgents gives the service what starts agents. Tests replace it.
func (s *Service) setAgents(launcher agent.Launcher) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.agents = launcher
}

// Context writes an open tour out as one document for an LLM: what `docent
// context` prints, read the way the reader is reading it now.
func (s *Service) Context(ctx context.Context, path string) (string, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValue(tourKey, path)

	s.mu.Lock()
	t, ok := s.open[path]
	s.mu.Unlock()

	if !ok {
		return "", observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "writing context")
	}

	document, err := briefing.Render(ctx, s.svc(path).Walker, t, nil)
	if err != nil {
		return "", observability.PrepareAndLogError(err, logger, span, "writing context")
	}

	return document, nil
}

// Agents lists the agents the reader could discuss a tour with, their
// default first.
func (s *Service) Agents(ctx context.Context) []agent.Agent {
	s.mu.Lock()
	launcher := s.agents
	s.mu.Unlock()

	if launcher == nil {
		return []agent.Agent{}
	}

	return launcher.Detect(ctx)
}

// StartAgent starts an agent on an open tour, in a terminal of cols by rows,
// and ends the one that was running. The frontend calls it only when the
// reader asks. It names an agent by id and a tour that is open, and nothing
// else: what is run comes from Docent's presets or the reader's own config,
// and what the agent is told comes from the tour as Docent reads it.
//
// An agent Docent doesn't restrict is confirmed in a dialog of the system's,
// once per run of the app, which nothing in the webview can answer.
func (s *Service) StartAgent(ctx context.Context, path, agentID string, cols, rows int) (*AgentSession, error) {
	ctx, span := s.tracer.StartSpan(ctx)
	defer span.End()

	logger := s.logger.WithValues(map[string]any{tourKey: path, "agent": agentID})

	s.mu.Lock()
	t, ok := s.open[path]
	launcher, host := s.agents, s.host
	dir := ""

	if f := s.holder(path); f != nil {
		dir = f.root
	}

	confirmed := s.confirmedAgents[agentID]
	s.mu.Unlock()

	if !ok || dir == "" {
		return nil, observability.PrepareAndLogError(fmt.Errorf("%q is not open: %w", path, ErrUnknownTour), logger, span, "starting agent")
	}

	if launcher == nil || host == nil || host.Emit == nil {
		return nil, observability.PrepareAndLogError(ErrNoAgents, logger, span, "starting agent")
	}

	found, err := launcher.Lookup(ctx, agentID)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "starting agent")
	}

	if !found.Restricted && !confirmed {
		if host.Confirm == nil || !host.Confirm(
			"Start "+found.Name+"?",
			"This agent comes from your config, and Docent doesn't restrict it. It will be given this tour, which may have been written by someone else, and whatever it is able to do it may do because of what the tour says.",
			"Start",
		) {
			return nil, observability.PrepareAndLogError(ErrAgentDeclined, logger, span, "starting agent")
		}

		s.mu.Lock()
		s.confirmedAgents[agentID] = true
		s.mu.Unlock()
	}

	walker := s.svc(path).Walker

	document, err := briefing.Render(ctx, walker, t, nil)
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "writing context")
	}

	// The agent may read the checkouts the tour's code is in, wherever they are.
	var readDirs []string

	for i := range t.Repos {
		if state, repoErr := walker.Repo(ctx, t, t.Repos[i].Name); repoErr == nil && state.Found && state.Root != "" {
			readDirs = append(readDirs, state.Root)
		}
	}

	s.StopAgent()

	s.mu.Lock()
	s.agentSeq++
	id := strconv.Itoa(s.agentSeq)
	s.mu.Unlock()

	session, err := launcher.Start(ctx, &agent.Request{
		ID:       agentID,
		Dir:      dir,
		Context:  document,
		ReadDirs: readDirs,
		Cols:     cols,
		Rows:     rows,
		Output: func(data []byte) {
			host.Emit(AgentOutputEvent, AgentOutput{ID: id, Data: base64.StdEncoding.EncodeToString(data)})
		},
		Exit: func(code int) {
			s.mu.Lock()
			if s.agent != nil && s.agent.id == id {
				s.agent = nil
			}
			s.mu.Unlock()

			host.Emit(AgentExitEvent, AgentExit{ID: id, Code: code})
		},
	})
	if err != nil {
		return nil, observability.PrepareAndLogError(err, logger, span, "starting agent")
	}

	s.mu.Lock()
	s.agent = &running{id: id, session: session}
	s.mu.Unlock()

	return &AgentSession{ID: id, Agent: found}, nil
}

// session finds the running agent by its session id.
func (s *Service) session(id string) (agent.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.agent == nil || s.agent.id != id {
		return nil, fmt.Errorf("session %q: %w", id, ErrNoSuchSession)
	}

	return s.agent.session, nil
}

// WriteAgent types into a running agent's terminal: the reader's keys.
func (s *Service) WriteAgent(id, data string) error {
	if len(data) > maxAgentInput {
		return ErrTooMuchInput
	}

	session, err := s.session(id)
	if err != nil {
		return err
	}

	return session.Write([]byte(data))
}

// ResizeAgent tells a running agent its terminal changed size.
func (s *Service) ResizeAgent(id string, cols, rows int) error {
	session, err := s.session(id)
	if err != nil {
		return err
	}

	return session.Resize(cols, rows)
}

// StopAgent ends the running agent, if there is one.
func (s *Service) StopAgent() {
	s.mu.Lock()
	current := s.agent
	s.agent = nil
	s.mu.Unlock()

	if current != nil {
		current.session.Stop()
	}
}
