// Package grafana reads what a `grafana` link card is about from the reader's
// own Grafana: an alert rule's state, or whether a dashboard still exists.
// A tour supplies only a UID, checked here before it is used. The host and
// the token come from the reader, never from a tour or a workspace file.
package grafana

import (
	"context"
	"regexp"
)

const (
	// Name names the integration: in the config, in `docent integrations`,
	// and as the name its token is stored under.
	Name = "grafana"
	// TokenEnvVar holds the token, ahead of the credential store.
	TokenEnvVar = "DOCENT_GRAFANA_TOKEN" //nolint:gosec // the variable's name, not a credential
	// HostEnvVar overrides the configured host.
	HostEnvVar = "DOCENT_GRAFANA_HOST"
)

// What a card is about.
const (
	KindAlert     = "alert"
	KindDashboard = "dashboard"
)

// The states a card can show. The frontend switches on these.
const (
	// An alert rule's states.
	StateFiring     = "firing"
	StatePending    = "pending"
	StateRecovering = "recovering"
	StateNormal     = "normal"
	StatePaused     = "paused"
	// StateNoData is a rule whose query returned nothing to judge.
	StateNoData = "nodata"
	// StateError is a rule that failed to evaluate.
	StateError = "error"

	// StateFound is a dashboard that exists.
	StateFound = "found"

	// StateNotFound is a rule or dashboard Grafana doesn't have, or that the
	// token can't see: drift of its own kind.
	StateNotFound = "not-found"
	// StateUnavailable is every failure to find out. Reason says which.
	StateUnavailable = "unavailable"
	// StateNoToken is an integration that is configured but has no token:
	// the card says how to give it one.
	StateNoToken = "no-token"
	// StateDisabled is an integration nobody set up: the card is a plain link.
	StateDisabled = "disabled"
)

// uid is what Grafana accepts as a UID: letters, digits, `-` and `_`, forty
// at most.
var uid = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

type (
	// Label is one label of an alert rule.
	Label struct {
		_     struct{} `json:"-"`
		Name  string   `json:"name"`
		Value string   `json:"value"`
	}

	// Status is everything a Grafana card shows. Text in it came from Grafana
	// and is shown as plain text, never rendered.
	Status struct {
		_     struct{} `json:"-"`
		State string   `json:"state"`
		// Reason says why, for StateUnavailable and StateNoToken.
		Reason string `json:"reason"`
		// Kind is KindAlert or KindDashboard.
		Kind  string `json:"kind"`
		Title string `json:"title"`
		// Folder is the folder the rule or dashboard is in.
		Folder string `json:"folder"`
		// Group is an alert rule's evaluation group.
		Group string `json:"group"`
		// URL is the rule's or dashboard's own page, to open in the browser.
		URL string `json:"url"`
		// Summary is an alert rule's `summary` annotation, or its description.
		Summary string `json:"summary"`
		// Problem is why an alert rule in StateError failed to evaluate.
		Problem string `json:"problem"`
		// Since is when the rule's oldest active instance became active, as
		// RFC 3339, or empty.
		Since string `json:"since"`
		// Evaluated is when the rule was last evaluated, as RFC 3339, or empty.
		Evaluated string `json:"evaluated"`
		// Labels are an alert rule's own labels, by name.
		Labels []Label `json:"labels"`
		// Firing and Pending count the rule's instances in each state.
		Firing  int `json:"firing"`
		Pending int `json:"pending"`
	}

	// Request names one alert rule or one dashboard.
	Request struct {
		_ struct{}
		// Kind is KindAlert or KindDashboard.
		Kind string
		UID  string
		// Fresh asks again even if an answer is remembered.
		Fresh bool
	}

	// Provider reads from one Grafana.
	Provider interface {
		// Status reads one alert rule or dashboard. It never fails: every way
		// of not finding out is a state, because a card must never break a step.
		Status(ctx context.Context, request *Request) Status
	}
)

// ValidUID reports whether s can be an alert rule's or a dashboard's UID. A
// UID from a tour is checked with this before it goes anywhere near a URL.
func ValidUID(s string) bool {
	return uid.MatchString(s)
}

// Empty returns a status in the given state with nothing else known, and its
// list present, so the frontend never meets a null.
func Empty(kind, state, reason string) Status {
	return Status{Kind: kind, State: state, Reason: reason, Labels: []Label{}}
}

// NoToken is the status of a card whose integration has no token. Its reason
// says how to give it one.
func NoToken(kind string) Status {
	return Empty(kind, StateNoToken, "Run `docent integrations set "+Name+"`, or set "+TokenEnvVar+", to see this "+noun(kind)+"'s status")
}

func noun(kind string) string {
	if kind == KindDashboard {
		return "dashboard"
	}

	return "alert"
}
