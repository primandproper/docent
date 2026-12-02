// Package tour discovers, parses and normalizes tours: CodeTour `.tour` files,
// optionally carrying Docent's extension fields.
package tour

import (
	"encoding/json"

	"github.com/primandproper/docent/internal/orderedjson"
)

// FormatVersion is the value of `docent` this build understands.
const FormatVersion = 1

// LinkKindFlag is the kind of card that names a feature flag instead of a URL.
const LinkKindFlag = "flag"

// KindPlan is the `kind` of a tour that proposes changes instead of
// describing code that exists.
const KindPlan = "plan"

// SideBefore is the `side` of a step that points at code a change removes.
const SideBefore = "before"

// LinkKinds are the kinds of link card.
var LinkKinds = []string{"grafana", "logs", "traces", "runbook", "pr", "issue", "doc", "url", LinkKindFlag}

type (
	// Tour is a parsed tour file. Fields from Docent's extensions are only
	// populated when the file sets `docent`.
	Tour struct {
		_ struct{} `json:"-"`

		// Raw is the document as written, with key order and unknown fields intact.
		Raw         *orderedjson.Value `json:"-"`
		GeneratedBy *GeneratedBy       `json:"generatedBy"`
		Map         *Map               `json:"map"`
		// Path is the absolute path of the tour file.
		Path string `json:"path"`
		// Root is the directory CodeTour-style `file` paths are relative to.
		Root        string `json:"root"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Ref         string `json:"ref"`
		NextTour    string `json:"nextTour"`
		// Kind is "plan" for a tour of proposed changes, or "".
		Kind  string `json:"kind"`
		Repos []Repo `json:"repos"`
		// Changes are a plan's proposed changes, in the order written.
		Changes    []Change `json:"changes"`
		Vars       []Var    `json:"vars"`
		Tags       []string `json:"tags"`
		ReviewedBy []Review `json:"reviewedBy"`
		Steps      []Step   `json:"steps"`
		// Format is the `docent` version, or 0 for a plain CodeTour file.
		Format    int  `json:"format"`
		IsPrimary bool `json:"isPrimary"`
	}

	// Repo is one entry of a tour's `repos`.
	Repo struct {
		_      struct{} `json:"-"`
		Name   string   `json:"name"`
		Remote string   `json:"remote"`
		Ref    string   `json:"ref"`
		Stamp  string   `json:"stamp"`
		Subdir string   `json:"subdir"`
	}

	// Change is one entry of a plan's `changes`: a unit of proposed work, the
	// size of one pull request, in one repo.
	Change struct {
		_           struct{} `json:"-"`
		Name        string   `json:"name"`
		Repo        string   `json:"repo"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		// Patch is a file in git's diff format, relative to the tour file.
		Patch string `json:"patch"`
		// Landed is the commit or pull request the change went in with, once
		// it has.
		Landed string `json:"landed"`
		// DependsOn names the changes this one is laid over.
		DependsOn []string `json:"dependsOn"`
	}

	// Var is one entry of a tour's `vars`.
	Var struct {
		_           struct{} `json:"-"`
		Name        string   `json:"name"`
		Default     string   `json:"default"`
		Description string   `json:"description"`
		Choices     []string `json:"choices"`
	}

	// Map is the tour's system map: inline Mermaid, or a file holding it.
	Map struct {
		_       struct{} `json:"-"`
		Mermaid string   `json:"mermaid"`
		File    string   `json:"file"`
	}

	// GeneratedBy records the provenance of an AI-drafted tour.
	GeneratedBy struct {
		_     struct{} `json:"-"`
		Agent string   `json:"agent"`
		Model string   `json:"model"`
		At    string   `json:"at"`
	}

	// Review records someone walking the tour and vouching for it.
	Review struct {
		_    struct{} `json:"-"`
		Name string   `json:"name"`
		At   string   `json:"at"`
		Ref  string   `json:"ref"`
	}

	// Position is a point in a file. CodeTour writes both fields 1-based.
	Position struct {
		_         struct{} `json:"-"`
		Line      int      `json:"line"`
		Character int      `json:"character"`
	}

	// Selection is a range of text in a file.
	Selection struct {
		_     struct{} `json:"-"`
		Start Position `json:"start"`
		End   Position `json:"end"`
	}

	// Anchor is an extra code reference on a step, shown as a tab.
	Anchor struct {
		_           struct{}   `json:"-"`
		Selection   *Selection `json:"selection"`
		Label       string     `json:"label"`
		Repo        string     `json:"repo"`
		File        string     `json:"file"`
		Pattern     string     `json:"pattern"`
		ContentHash string     `json:"contentHash"`
		Line        int        `json:"line"`
	}

	// Link is a link card to an external system.
	Link struct {
		_           struct{} `json:"-"`
		Kind        string   `json:"kind"`
		Title       string   `json:"title"`
		URL         string   `json:"url"`
		Description string   `json:"description"`
		// Flag is the key of the feature flag a `flag` card is about.
		Flag string `json:"flag"`
		// Project is the integration's project the flag is in, when it isn't
		// the configured one.
		Project string `json:"project"`
	}

	// Step is one stop on a tour.
	Step struct {
		_ struct{} `json:"-"`

		Selection *Selection `json:"selection"`
		// Visual is the step's structured visual, as written.
		Visual      json.RawMessage `json:"visual"`
		ID          string          `json:"id"`
		Title       string          `json:"title"`
		Description string          `json:"description"`
		File        string          `json:"file"`
		Directory   string          `json:"directory"`
		URI         string          `json:"uri"`
		Pattern     string          `json:"pattern"`
		Repo        string          `json:"repo"`
		Body        string          `json:"body"`
		Layout      string          `json:"layout"`
		// Transition asks for an animation on arriving from the step before.
		Transition string `json:"transition"`
		Ref        string `json:"ref"`
		// Change names the change of a plan the step is about. Its code is
		// then read as that change leaves it.
		Change string `json:"change"`
		// Side is "before" to read the code as it is before the step's change.
		Side        string   `json:"side"`
		ContentHash string   `json:"contentHash"`
		Anchors     []Anchor `json:"anchors"`
		MapFocus    []string `json:"mapFocus"`
		Links       []Link   `json:"links"`
		Line        int      `json:"line"`
	}
)

// IsDocent reports whether the tour opted in to Docent's extension fields.
func (t *Tour) IsDocent() bool {
	return t.Format > 0
}

// IsPlan reports whether the tour proposes changes.
func (t *Tour) IsPlan() bool {
	return t.IsDocent() && t.Kind == KindPlan
}

// ChangeNamed returns the change with that name, or nil.
func (t *Tour) ChangeNamed(name string) *Change {
	for i := range t.Changes {
		if t.Changes[i].Name == name {
			return &t.Changes[i]
		}
	}

	return nil
}

// StepLabel names a step for diagnostics: its id, or "#N" counting from one.
func (t *Tour) StepLabel(index int) string {
	if index >= 0 && index < len(t.Steps) && t.Steps[index].ID != "" {
		return t.Steps[index].ID
	}

	return stepNumber(index)
}
