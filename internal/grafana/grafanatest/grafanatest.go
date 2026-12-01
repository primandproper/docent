// Package grafanatest is a stand-in Grafana: enough of its HTTP API to
// exercise the provider and to build the browser-test fixture, with a few
// alert rules and dashboards in each state a card has to cope with.
package grafanatest

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

const (
	// Token is the service account token the server accepts.
	Token = "glsa_00000000TestToken_0a1b2c3d" //nolint:gosec // a made-up token for the stand-in server

	// The alert rules the server has, by UID.
	FiringRule  = "be4x9k2firing"
	PendingRule = "ce5y0l3pending"
	NormalRule  = "df6z1m4normal"
	NoDataRule  = "eg7a2n5nodata"
	ErrorRule   = "fh8b3o6error"
	PausedRule  = "gi9c4p7paused"
	// RateLimitedRule is a rule UID the server always answers 429 for.
	RateLimitedRule = "hj0d5q8limited"

	// Dashboard is a dashboard in a folder.
	Dashboard = "abc123"
	// LooseDashboard has no folder, and a link that isn't on Grafana's own site.
	LooseDashboard = "loose456"
	// HiddenDashboard is one the token isn't allowed to read.
	HiddenDashboard = "hidden789"

	message = "message"
)

//go:embed grafana.json
var grafanaJSON []byte

type (
	group struct {
		Name      string           `json:"name"`
		File      string           `json:"file"`
		FolderUID string           `json:"folderUid"`
		Rules     []map[string]any `json:"rules"`
	}

	contents struct {
		Dashboards map[string]map[string]any `json:"dashboards"`
		Groups     []group                   `json:"groups"`
	}

	// Server is the stand-in. Its URL and Client come from the embedded
	// httptest server; hand Client().Transport to the provider.
	Server struct {
		*httptest.Server
		_        struct{}
		contents contents
		// requests are the paths asked for, with their queries, in order.
		requests []string
		// Old makes the server behave like a Grafana from before 12.4, which
		// ignores `rule_uid` and answers with every rule.
		Old bool
		mu  sync.Mutex
	}
)

// NewServer starts the stand-in. Close it when done.
func NewServer() *Server {
	s := &Server{}

	if err := json.Unmarshal(grafanaJSON, &s.contents); err != nil {
		panic("grafanatest: grafana.json: " + err.Error())
	}

	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.handle))

	return s
}

// Requests returns what has been asked for so far.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.requests...)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.URL.RequestURI())
	old := s.Old
	s.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer "+Token {
		respond(w, http.StatusUnauthorized, map[string]any{message: "Unauthorized"})
		return
	}

	switch {
	case r.URL.Path == "/api/prometheus/grafana/api/v1/rules":
		s.rules(w, r.URL.Query().Get("rule_uid"), old)
	case strings.HasPrefix(r.URL.Path, "/api/dashboards/uid/"):
		s.dashboard(w, strings.TrimPrefix(r.URL.Path, "/api/dashboards/uid/"))
	default:
		respond(w, http.StatusNotFound, map[string]any{message: "Not found"})
	}
}

func (s *Server) rules(w http.ResponseWriter, ruleUID string, old bool) {
	if ruleUID == RateLimitedRule {
		respond(w, http.StatusTooManyRequests, map[string]any{message: "Too many requests"})
		return
	}

	groups := s.contents.Groups

	if !old && ruleUID != "" {
		groups = []group{}

		for i := range s.contents.Groups {
			kept := s.contents.Groups[i]
			kept.Rules = nil

			for _, rule := range s.contents.Groups[i].Rules {
				if rule["uid"] == ruleUID {
					kept.Rules = append(kept.Rules, rule)
				}
			}

			if len(kept.Rules) > 0 {
				groups = append(groups, kept)
			}
		}
	}

	respond(w, http.StatusOK, map[string]any{"status": "success", "data": map[string]any{"groups": groups}})
}

func (s *Server) dashboard(w http.ResponseWriter, dashboardUID string) {
	if dashboardUID == HiddenDashboard {
		respond(w, http.StatusForbidden, map[string]any{message: "Access denied"})
		return
	}

	found, ok := s.contents.Dashboards[dashboardUID]
	if !ok {
		respond(w, http.StatusNotFound, map[string]any{message: "Dashboard not found"})
		return
	}

	respond(w, http.StatusOK, found)
}

func respond(w http.ResponseWriter, status int, body any) {
	encoded, err := json.Marshal(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encoded) //nolint:errcheck // a test server
}
