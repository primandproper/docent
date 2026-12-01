package grafana

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/primandproper/docent/internal/integration"

	"github.com/primandproper/primitives-go/v2/cache"
	"github.com/primandproper/primitives-go/v2/cache/memory"
	"github.com/primandproper/primitives-go/v2/clock"
	"github.com/primandproper/primitives-go/v2/observability/logging"
	"github.com/primandproper/primitives-go/v2/observability/tracing"
)

const (
	o11yName = "grafana"

	// service is Grafana's name as a reader knows it.
	service = "Grafana"
)

type (
	// Config is what the Grafana provider is built from. None of it ever
	// comes from a tour or a workspace file.
	Config struct {
		_              struct{}
		Logger         logging.Logger
		TracerProvider tracing.Provider
		// Token returns the service account token, or "" when there is none.
		// It is asked on every lookup, so a token stored while the app is
		// open is found without restarting it.
		Token func(ctx context.Context) (string, error)
		// Host returns the https origin to ask. Grafana has no host of its
		// own: every reader's is theirs.
		Host func() string
		// Transport overrides how requests are sent. Tests set it.
		Transport http.RoundTripper
		// Clock overrides the clock answers are aged by. Tests set it.
		Clock clock.Clock
	}

	client struct {
		_       struct{}
		logger  logging.Logger
		tracer  tracing.Tracer
		token   func(ctx context.Context) (string, error)
		host    func() string
		clock   clock.Clock
		http    *integration.Client
		answers cache.Cache[answer]
	}

	answer struct {
		_      struct{}
		at     time.Time
		status Status
	}

	// What Grafana sends, as far as a card needs it.
	rawAlert struct {
		State    string `json:"state"`
		ActiveAt string `json:"activeAt"`
	}

	rawRule struct {
		Labels         map[string]string `json:"labels"`
		Annotations    map[string]string `json:"annotations"`
		UID            string            `json:"uid"`
		Name           string            `json:"name"`
		State          string            `json:"state"`
		Health         string            `json:"health"`
		LastError      string            `json:"lastError"`
		ActiveAt       string            `json:"activeAt"`
		LastEvaluation string            `json:"lastEvaluation"`
		Alerts         []rawAlert        `json:"alerts"`
		IsPaused       bool              `json:"isPaused"`
	}

	rawGroup struct {
		Name  string    `json:"name"`
		File  string    `json:"file"`
		Rules []rawRule `json:"rules"`
	}

	rawRules struct {
		Data struct {
			Groups []rawGroup `json:"groups"`
		} `json:"data"`
	}

	rawDashboard struct {
		Meta struct {
			URL         string `json:"url"`
			FolderTitle string `json:"folderTitle"`
		} `json:"meta"`
		Dashboard struct {
			Title string `json:"title"`
		} `json:"dashboard"`
	}
)

var _ Provider = (*client)(nil)

// New returns a provider that reads from Grafana's HTTP API.
func New(cfg *Config) (Provider, error) {
	httpClient, err := integration.NewClient(service, cfg.Transport, cfg.Logger, cfg.TracerProvider)
	if err != nil {
		return nil, err
	}

	// The cache drops an answer after a minute by its own clock and holds
	// only so many. Status still checks an answer's age against c.clock,
	// which is the one a test can move.
	answers, err := memory.NewInMemoryCache[answer](integration.Remember, memory.WithMaxEntries(integration.MaxRemembered, memory.EvictLeastRecentlyUsed))
	if err != nil {
		return nil, fmt.Errorf("building the memory of Grafana's answers: %w", err)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewClock()
	}

	return &client{
		logger:  logging.NewNamedLogger(cfg.Logger, o11yName),
		tracer:  tracing.NewNamedTracer(cfg.TracerProvider, o11yName),
		token:   cfg.Token,
		host:    cfg.Host,
		clock:   clk,
		http:    httpClient,
		answers: answers,
	}, nil
}

// Origin checks a configured host and returns it as an origin to build URLs
// on: https, a host, and nothing else. problem says what is wrong with it.
func Origin(host string) (origin, problem string) {
	return integration.Origin(service, host, "")
}

func (c *client) Status(ctx context.Context, request *Request) Status {
	ctx, span := c.tracer.StartSpan(ctx)
	defer span.End()

	logger := c.logger.WithValues(map[string]any{"kind": request.Kind, "uid": request.UID})

	unavailable := func(reason string) Status {
		logger.WithValue("reason", reason).Info("grafana status unavailable")

		return Empty(request.Kind, StateUnavailable, reason)
	}

	// Checked again here, whatever the caller did: the UID goes into a URL.
	if request.Kind != KindAlert && request.Kind != KindDashboard {
		return unavailable("a Grafana card is about an alert or a dashboard")
	}

	if !ValidUID(request.UID) {
		return unavailable("the UID has characters a UID can't have")
	}

	token := ""

	if c.token != nil {
		var err error
		if token, err = c.token(ctx); err != nil {
			logger.Error("reading the Grafana token", err)

			return unavailable("the credential store couldn't be read")
		}
	}

	if token == "" {
		return NoToken(request.Kind)
	}

	if !integration.ValidToken(token) {
		return unavailable("the Grafana token has characters a token can't have")
	}

	host := ""
	if c.host != nil {
		host = c.host()
	}

	origin, problem := Origin(host)
	if problem != "" {
		return unavailable(problem)
	}

	cacheKey := strings.Join([]string{origin, request.Kind, request.UID}, "\n")

	if !request.Fresh {
		// A miss, or a cache that can't answer, just means asking again.
		if remembered, cacheErr := c.answers.Get(ctx, cacheKey); cacheErr == nil && remembered != nil && c.clock.Since(remembered.at) < integration.Remember {
			return remembered.status
		}
	}

	var (
		status Status
		failed *integration.Problem
	)

	if request.Kind == KindAlert {
		status, failed = c.alert(ctx, origin, request.UID, "Bearer "+token)
	} else {
		status, failed = c.dashboard(ctx, origin, request.UID, "Bearer "+token)
	}

	switch {
	case failed == nil:
	case failed.NotFound:
		status = Empty(request.Kind, StateNotFound, "")
	default:
		// A failure to find out is not remembered.
		return unavailable(failed.Reason)
	}

	if err := c.answers.Set(ctx, cacheKey, &answer{at: c.clock.Now(), status: status}); err != nil {
		logger.Error("remembering a Grafana status", err)
	}

	logger.WithValue("state", status.State).Info("read grafana status")

	return status
}

// alert reads one alert rule's state. Grafana 12.4 and later answer with
// that rule alone; an older one ignores `rule_uid` and answers with every
// rule the token can see, so the rule is looked for by UID either way.
func (c *client) alert(ctx context.Context, origin, ruleUID, authorization string) (Status, *integration.Problem) {
	rules, failed := integration.Get[rawRules](ctx, c.http, origin+"/api/prometheus/grafana/api/v1/rules?rule_uid="+url.QueryEscape(ruleUID), authorization)
	if failed != nil {
		return Status{}, failed
	}

	for i := range rules.Data.Groups {
		group := &rules.Data.Groups[i]

		for j := range group.Rules {
			if group.Rules[j].UID == ruleUID {
				return alertStatus(origin, group, &group.Rules[j]), nil
			}
		}
	}

	// A rule in a folder the token can't read is left out, the same as one
	// that isn't there.
	return Status{}, &integration.Problem{NotFound: true}
}

func alertStatus(origin string, group *rawGroup, rule *rawRule) Status {
	out := Empty(KindAlert, alertState(rule), "")
	out.Title, out.Group, out.Folder = rule.Name, group.Name, group.File
	out.URL = origin + "/alerting/grafana/" + url.PathEscape(rule.UID) + "/view"
	out.Since, out.Evaluated = moment(rule.ActiveAt), moment(rule.LastEvaluation)

	if out.Summary = rule.Annotations["summary"]; out.Summary == "" {
		out.Summary = rule.Annotations["description"]
	}

	if out.State == StateError {
		out.Problem = rule.LastError
	}

	for name, value := range rule.Labels {
		out.Labels = append(out.Labels, Label{Name: name, Value: value})
	}

	sort.Slice(out.Labels, func(i, j int) bool { return out.Labels[i].Name < out.Labels[j].Name })

	for i := range rule.Alerts {
		// An instance's state can carry a reason: "Normal (Paused)".
		switch state, _, _ := strings.Cut(rule.Alerts[i].State, " "); strings.ToLower(state) {
		case "alerting", "firing":
			out.Firing++
		case "pending":
			out.Pending++
		}
	}

	return out
}

// alertState is the one word a card leads with. A rule that is paused, that
// failed to evaluate or that had no data says so ahead of whether it fired.
func alertState(rule *rawRule) string {
	switch {
	case rule.IsPaused:
		return StatePaused
	case rule.Health == "error" || rule.Health == "err":
		return StateError
	case rule.Health == "nodata":
		return StateNoData
	}

	switch rule.State {
	case "firing":
		return StateFiring
	case "pending":
		return StatePending
	case "recovering":
		return StateRecovering
	default:
		return StateNormal
	}
}

// moment keeps a timestamp only if it is one, and not Go's zero time, which
// is what Grafana sends for "never".
func moment(s string) string {
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || at.IsZero() || at.Year() <= 1 {
		return ""
	}

	return at.UTC().Format(time.RFC3339)
}

// dashboard reads whether one dashboard exists, and what it is called.
func (c *client) dashboard(ctx context.Context, origin, dashboardUID, authorization string) (Status, *integration.Problem) {
	found, failed := integration.Get[rawDashboard](ctx, c.http, origin+"/api/dashboards/uid/"+url.PathEscape(dashboardUID), authorization)
	if failed != nil {
		return Status{}, failed
	}

	out := Empty(KindDashboard, StateFound, "")
	out.Title, out.Folder = found.Dashboard.Title, found.Meta.FolderTitle
	out.URL = origin + "/d/" + url.PathEscape(dashboardUID)

	// Grafana's own link to the dashboard, when it gives one on its own site.
	if strings.HasPrefix(found.Meta.URL, "/") && !strings.HasPrefix(found.Meta.URL, "//") {
		out.URL = origin + found.Meta.URL
	}

	return out, nil
}
