package grafana_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/primandproper/docent/internal/grafana"
	"github.com/primandproper/docent/internal/grafana/grafanatest"

	clockmock "github.com/primandproper/primitives-go/v2/clock/mock"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

func token(context.Context) (string, error) { return grafanatest.Token, nil }

func alert(uid string) *grafana.Request {
	return &grafana.Request{Kind: grafana.KindAlert, UID: uid}
}

func dashboard(uid string) *grafana.Request {
	return &grafana.Request{Kind: grafana.KindDashboard, UID: uid}
}

func newProvider(t *testing.T, server *grafanatest.Server, cfg *grafana.Config) grafana.Provider {
	t.Helper()

	if cfg == nil {
		cfg = &grafana.Config{}
	}

	if cfg.Token == nil {
		cfg.Token = token
	}

	if cfg.Host == nil {
		cfg.Host = func() string { return server.URL }
	}

	cfg.Transport = server.Client().Transport

	provider, err := grafana.New(cfg)
	must.NoError(t, err)

	return provider
}

func TestAlert(T *testing.T) {
	T.Parallel()

	T.Run("a firing rule says what it is, since when, and how many instances are in each state", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		status := newProvider(t, server, nil).Status(t.Context(), alert(grafanatest.FiringRule))

		test.Eq(t, grafana.Status{
			State: grafana.StateFiring, Kind: grafana.KindAlert,
			Title: "Update latency p99 is high", Folder: "Catalog", Group: "items",
			URL:     server.URL + "/alerting/grafana/" + grafanatest.FiringRule + "/view",
			Summary: "p99 update latency is over 800ms",
			Since:   "2026-11-30T08:15:00Z", Evaluated: "2026-11-30T09:00:00Z",
			Labels: []grafana.Label{{Name: "severity", Value: "page"}, {Name: "team", Value: "catalog"}},
			Firing: 2, Pending: 1,
		}, status)

		// One request, for that rule alone, carrying the token as a bearer.
		test.Eq(t, []string{"/api/prometheus/grafana/api/v1/rules?rule_uid=" + grafanatest.FiringRule}, server.Requests())
	})

	T.Run("the token is no part of what the frontend is sent", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		provider := newProvider(t, server, nil)

		for _, request := range []*grafana.Request{alert(grafanatest.FiringRule), dashboard(grafanatest.Dashboard)} {
			encoded, err := json.Marshal(provider.Status(t.Context(), request))
			must.NoError(t, err)
			test.StrNotContains(t, string(encoded), grafanatest.Token)
		}
	})

	T.Run("each state a rule can be in is its own, with health and a pause ahead of whether it fired", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		provider := newProvider(t, server, nil)

		for uid, want := range map[string]string{
			grafanatest.FiringRule:  grafana.StateFiring,
			grafanatest.PendingRule: grafana.StatePending,
			grafanatest.NormalRule:  grafana.StateNormal,
			grafanatest.NoDataRule:  grafana.StateNoData,
			grafanatest.ErrorRule:   grafana.StateError,
			grafanatest.PausedRule:  grafana.StatePaused,
			"nosuchrule":            grafana.StateNotFound,
		} {
			status := provider.Status(t.Context(), alert(uid))
			test.Eq(t, want, status.State, test.Sprint(uid))
			test.NotNil(t, status.Labels, test.Sprint(uid))
		}

		pending := provider.Status(t.Context(), alert(grafanatest.PendingRule))
		test.Eq(t, "Hit rate under 80% for five minutes", pending.Summary)

		normal := provider.Status(t.Context(), alert(grafanatest.NormalRule))
		test.Eq(t, "", normal.Since)
		test.Eq(t, 0, normal.Firing+normal.Pending)

		failed := provider.Status(t.Context(), alert(grafanatest.ErrorRule))
		test.StrContains(t, failed.Problem, "datasource not found")
	})

	T.Run("a Grafana from before 12.4 answers with every rule, and the right one is still found", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		server.Old = true
		t.Cleanup(server.Close)

		provider := newProvider(t, server, nil)

		status := provider.Status(t.Context(), alert(grafanatest.ErrorRule))
		test.Eq(t, grafana.StateError, status.State)
		test.Eq(t, "Queue depth", status.Title)
		test.Eq(t, "worker", status.Group)

		test.Eq(t, grafana.StateNotFound, provider.Status(t.Context(), alert("nosuchrule")).State)
	})
}

func TestDashboard(T *testing.T) {
	T.Parallel()

	T.Run("a dashboard that exists says its title, its folder and where it is", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		status := newProvider(t, server, nil).Status(t.Context(), dashboard(grafanatest.Dashboard))

		test.Eq(t, grafana.Status{
			State: grafana.StateFound, Kind: grafana.KindDashboard, Title: "Items", Folder: "Catalog",
			URL: server.URL + "/d/abc123/items", Labels: []grafana.Label{},
		}, status)
		test.Eq(t, []string{"/api/dashboards/uid/" + grafanatest.Dashboard}, server.Requests())
	})

	T.Run("a link that isn't on Grafana's own site is not taken", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		status := newProvider(t, server, nil).Status(t.Context(), dashboard(grafanatest.LooseDashboard))
		test.Eq(t, grafana.StateFound, status.State)
		test.Eq(t, server.URL+"/d/"+grafanatest.LooseDashboard, status.URL)
	})

	T.Run("gone is not found, and one the token can't see says so", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		provider := newProvider(t, server, nil)

		test.Eq(t, grafana.StateNotFound, provider.Status(t.Context(), dashboard("nosuchboard")).State)

		hidden := provider.Status(t.Context(), dashboard(grafanatest.HiddenDashboard))
		test.Eq(t, grafana.StateUnavailable, hidden.State)
		test.StrContains(t, hidden.Reason, "refused the token")
	})
}

func TestProvider(T *testing.T) {
	T.Parallel()

	T.Run("every failure is a state with a reason, never an error", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		limited := newProvider(t, server, nil).Status(t.Context(), alert(grafanatest.RateLimitedRule))
		test.Eq(t, grafana.StateUnavailable, limited.State)
		test.StrContains(t, limited.Reason, "rate limiting")

		refused := newProvider(t, server, &grafana.Config{Token: func(context.Context) (string, error) { return "glsa_wrong", nil }}).
			Status(t.Context(), alert(grafanatest.FiringRule))
		test.Eq(t, grafana.StateUnavailable, refused.State)
		test.StrContains(t, refused.Reason, "refused the token")

		broken := newProvider(t, server, &grafana.Config{Token: func(context.Context) (string, error) { return "", errors.New("locked") }}).
			Status(t.Context(), alert(grafanatest.FiringRule))
		test.Eq(t, grafana.StateUnavailable, broken.State)
		test.StrContains(t, broken.Reason, "credential store")

		gone := grafanatest.NewServer()
		provider := newProvider(t, gone, nil)
		gone.Close()

		unreachable := provider.Status(t.Context(), dashboard(grafanatest.Dashboard))
		test.Eq(t, grafana.StateUnavailable, unreachable.State)
		test.StrContains(t, unreachable.Reason, "Grafana can't be reached")
	})

	T.Run("with no token nothing is asked, and the card says how to give it one", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		status := newProvider(t, server, &grafana.Config{Token: func(context.Context) (string, error) { return "", nil }}).
			Status(t.Context(), alert(grafanatest.FiringRule))
		test.Eq(t, grafana.StateNoToken, status.State)
		test.StrContains(t, status.Reason, "docent integrations set grafana")
		test.Len(t, 0, server.Requests())
	})

	T.Run("a UID that isn't a UID, or a card about neither, never reaches the network", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		provider := newProvider(t, server, nil)

		for _, request := range []*grafana.Request{
			alert("../../admin"), alert("a b"), alert(""), dashboard("abc/def"), dashboard(strings.Repeat("a", 41)),
			{Kind: "panel", UID: "abc123"},
		} {
			test.Eq(t, grafana.StateUnavailable, provider.Status(t.Context(), request).State, test.Sprint(request))
		}

		test.Len(t, 0, server.Requests())
	})

	T.Run("the token only goes to an https origin the reader configured, and a redirect is not followed", func(t *testing.T) {
		t.Parallel()

		var elsewhere []string

		thief := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			elsewhere = append(elsewhere, r.Header.Get("Authorization"))
		}))
		t.Cleanup(thief.Close)

		redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, thief.URL+r.URL.Path, http.StatusFound)
		}))
		t.Cleanup(redirector.Close)

		redirecting, err := grafana.New(&grafana.Config{Host: func() string { return redirector.URL }, Token: token, Transport: redirector.Client().Transport})
		must.NoError(t, err)

		redirected := redirecting.Status(t.Context(), dashboard(grafanatest.Dashboard))
		test.Eq(t, grafana.StateUnavailable, redirected.State)
		test.StrContains(t, redirected.Reason, "redirects")
		test.Len(t, 0, elsewhere)

		// No host at all is one of the ways a host can be wrong: Grafana has none of its own.
		for _, host := range []string{"", "http://grafana.example.com", "grafana.example.com", "https://user:pw@grafana.example.com", "https://grafana.example.com/path", "https://grafana.example.com?x=1", "file:///etc/passwd"} {
			provider, newErr := grafana.New(&grafana.Config{Host: func() string { return host }, Token: token})
			must.NoError(t, newErr)

			status := provider.Status(t.Context(), dashboard(grafanatest.Dashboard))
			test.Eq(t, grafana.StateUnavailable, status.State, test.Sprint(host))
			test.NotEq(t, "", status.Reason, test.Sprint(host))
		}
	})

	T.Run("an answer is remembered for a minute, unless a fresh one is asked for", func(t *testing.T) {
		t.Parallel()

		server := grafanatest.NewServer()
		t.Cleanup(server.Close)

		now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
		provider := newProvider(t, server, &grafana.Config{Clock: &clockmock.ClockMock{
			NowFunc: func() time.Time { return now },
			//nolint:gocritic // `now.Sub` would fix now as it is here, and the test moves it
			SinceFunc: func(at time.Time) time.Duration { return now.Sub(at) },
		}})

		provider.Status(t.Context(), alert(grafanatest.FiringRule))
		provider.Status(t.Context(), alert(grafanatest.FiringRule))
		test.Len(t, 1, server.Requests())

		// A dashboard with the same UID as a rule would be another answer.
		provider.Status(t.Context(), dashboard(grafanatest.FiringRule))
		test.Len(t, 2, server.Requests())

		fresh := alert(grafanatest.FiringRule)
		fresh.Fresh = true
		provider.Status(t.Context(), fresh)
		test.Len(t, 3, server.Requests())

		now = now.Add(61 * time.Second)
		provider.Status(t.Context(), alert(grafanatest.FiringRule))
		test.Len(t, 4, server.Requests())

		// Something that isn't there is remembered too; a failure is not.
		provider.Status(t.Context(), alert("nosuchrule"))
		provider.Status(t.Context(), alert("nosuchrule"))
		provider.Status(t.Context(), alert(grafanatest.RateLimitedRule))
		provider.Status(t.Context(), alert(grafanatest.RateLimitedRule))
		test.Len(t, 7, server.Requests())
	})
}

func TestMemory(T *testing.T) {
	T.Parallel()

	T.Run("it answers what it was given, and not found otherwise", func(t *testing.T) {
		t.Parallel()

		memory := &grafana.Memory{Statuses: map[string]grafana.Status{
			"alert/abc": grafana.Empty(grafana.KindAlert, grafana.StateFiring, ""),
		}}

		test.Eq(t, grafana.StateFiring, memory.Status(t.Context(), alert("abc")).State)
		test.Eq(t, grafana.StateNotFound, memory.Status(t.Context(), dashboard("abc")).State)
		test.Len(t, 2, memory.Asked)
	})
}
