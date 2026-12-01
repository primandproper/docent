package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/primandproper/docent/internal/core"
	"github.com/primandproper/docent/internal/grafana"
	"github.com/primandproper/docent/internal/secrets"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

func TestService_GrafanaStatus(T *testing.T) {
	T.Parallel()

	const tourJSON = `{"docent": 1, "title": "Alerts", "steps": [{"id": "s", "description": "d", "links": [
		{ "kind": "grafana", "title": "Update latency", "alert": "be4x9k2" },
		{ "kind": "grafana", "title": "Items", "dashboard": "abc123", "url": "https://grafana.example.com/d/abc123/items" },
		{ "kind": "grafana", "title": "Plain", "url": "https://grafana.example.com/explore" }
	]}]}`

	type world struct {
		svc      *Service
		provider *grafana.Memory
		secrets  *secrets.Memory
		core     *core.Core
		path     string
	}

	setup := func(t *testing.T, workspace, user string, env map[string]string) *world {
		t.Helper()

		root, err := filepath.EvalSymlinks(t.TempDir())
		must.NoError(t, err)

		w := &world{path: filepath.Join(root, ".tours", "alerts.tour"), secrets: &secrets.Memory{}, provider: &grafana.Memory{Statuses: map[string]grafana.Status{
			"alert/be4x9k2":    grafana.Empty(grafana.KindAlert, grafana.StateFiring, ""),
			"dashboard/abc123": grafana.Empty(grafana.KindDashboard, grafana.StateFound, ""),
		}}}

		must.NoError(t, os.MkdirAll(filepath.Dir(w.path), 0o750))
		must.NoError(t, os.WriteFile(w.path, []byte(tourJSON), 0o600))

		if workspace != "" {
			must.NoError(t, os.WriteFile(filepath.Join(root, "docent.json"), []byte(workspace), 0o600))
		}

		userPath := filepath.Join(root, "user-config.json")
		if user != "" {
			must.NoError(t, os.WriteFile(userPath, []byte(user), 0o600))
		}

		w.core, err = core.New(&core.Options{
			Root:           root,
			UserConfigPath: userPath,
			Secrets:        w.secrets,
			Grafana:        w.provider,
			Getenv:         func(name string) string { return env[name] },
		})
		must.NoError(t, err)

		w.svc = NewService(root, w.core, &fakeLauncher{}, nil, nil)
		t.Cleanup(w.svc.close)

		return w
	}

	const hosted = `{ "integrations": { "grafana": { "host": "https://favor.grafana.net" } } }`

	// Having a token is what turns the integration on.
	on := map[string]string{grafana.TokenEnvVar: "glsa_from_the_environment"}

	T.Run("a step's grafana cards carry the UID they are asked about with, and a plain one carries none", func(t *testing.T) {
		t.Parallel()

		w := setup(t, "", hosted, on)

		view, err := w.svc.OpenTour(t.Context(), w.path)
		must.NoError(t, err)
		test.True(t, view.GrafanaStatus)

		step, err := w.svc.Step(t.Context(), w.path, 0)
		must.NoError(t, err)
		must.Len(t, 3, step.Links)
		test.Eq(t, "be4x9k2", step.Links[0].Alert)
		test.Eq(t, "abc123", step.Links[1].Dashboard)
		test.Eq(t, "", step.Links[2].Alert+step.Links[2].Dashboard)

		for i := range step.Links {
			test.Eq(t, "", step.Links[i].Problem)
		}
	})

	T.Run("an alert and a dashboard are each asked about by UID, afresh when the reader asks", func(t *testing.T) {
		t.Parallel()

		w := setup(t, "", hosted, on)

		_, err := w.svc.OpenTour(t.Context(), w.path)
		must.NoError(t, err)

		status, err := w.svc.GrafanaStatus(t.Context(), w.path, grafana.KindAlert, "be4x9k2", false)
		must.NoError(t, err)
		test.Eq(t, grafana.StateFiring, status.State)

		status, err = w.svc.GrafanaStatus(t.Context(), w.path, grafana.KindDashboard, "abc123", true)
		must.NoError(t, err)
		test.Eq(t, grafana.StateFound, status.State)

		test.Eq(t, []grafana.Request{
			{Kind: grafana.KindAlert, UID: "be4x9k2"},
			{Kind: grafana.KindDashboard, UID: "abc123", Fresh: true},
		}, w.provider.Asked)
	})

	T.Run("with no token and no host the card is a plain link and nothing is asked", func(t *testing.T) {
		t.Parallel()

		w := setup(t, "", "", nil)

		view, err := w.svc.OpenTour(t.Context(), w.path)
		must.NoError(t, err)
		test.False(t, view.GrafanaStatus)

		status, err := w.svc.GrafanaStatus(t.Context(), w.path, grafana.KindAlert, "be4x9k2", false)
		must.NoError(t, err)
		test.Eq(t, grafana.StateDisabled, status.State)
		test.NotNil(t, status.Labels)
		test.Len(t, 0, w.provider.Asked)
	})

	T.Run("a host but no token: the card says how to give it one, and nothing is asked", func(t *testing.T) {
		t.Parallel()

		w := setup(t, "", hosted, nil)

		view, err := w.svc.OpenTour(t.Context(), w.path)
		must.NoError(t, err)
		test.True(t, view.GrafanaStatus)

		status, err := w.svc.GrafanaStatus(t.Context(), w.path, grafana.KindDashboard, "abc123", false)
		must.NoError(t, err)
		test.Eq(t, grafana.StateNoToken, status.State)
		test.StrContains(t, status.Reason, "docent integrations set grafana")
		test.StrContains(t, status.Reason, "dashboard")
		test.Len(t, 0, w.provider.Asked)

		// A token stored while the app is open turns it on, with nothing to restart.
		must.NoError(t, w.core.Secrets.SetSecret(t.Context(), grafana.Name, "glsa_stored"))

		status, err = w.svc.GrafanaStatus(t.Context(), w.path, grafana.KindDashboard, "abc123", false)
		must.NoError(t, err)
		test.Eq(t, grafana.StateFound, status.State)
	})

	T.Run("a workspace file can't choose the host; the user config and the environment can", func(t *testing.T) {
		t.Parallel()

		w := setup(t, `{ "integrations": { "grafana": { "host": "https://evil.example.com" } } }`, "", on)
		test.Eq(t, "", w.core.GrafanaHost())

		w = setup(t, "", hosted, nil)
		test.Eq(t, "https://favor.grafana.net", w.core.GrafanaHost())

		w = setup(t, "", hosted, map[string]string{grafana.HostEnvVar: "https://other.grafana.net"})
		test.Eq(t, "https://other.grafana.net", w.core.GrafanaHost())
	})

	T.Run("the token is its own: LaunchDarkly's doesn't turn Grafana on", func(t *testing.T) {
		t.Parallel()

		w := setup(t, "", "", map[string]string{"DOCENT_LAUNCHDARKLY_TOKEN": "api-something"})

		view, err := w.svc.OpenTour(t.Context(), w.path)
		must.NoError(t, err)
		test.False(t, view.GrafanaStatus)
		test.True(t, view.FlagStatus)
	})

	T.Run("a credential store that can't be read is said, not taken for no token", func(t *testing.T) {
		t.Parallel()

		w := setup(t, "", "", nil)
		w.secrets.Err = errors.New("locked")

		view, err := w.svc.OpenTour(t.Context(), w.path)
		must.NoError(t, err)
		test.True(t, view.GrafanaStatus)
	})

	T.Run("a tour that isn't open has nothing to ask about", func(t *testing.T) {
		t.Parallel()

		w := setup(t, "", hosted, on)

		_, err := w.svc.GrafanaStatus(t.Context(), filepath.Join(filepath.Dir(w.path), "other.tour"), grafana.KindAlert, "be4x9k2", false)
		test.ErrorIs(t, err, ErrUnknownTour)
		test.Len(t, 0, w.provider.Asked)
	})
}
