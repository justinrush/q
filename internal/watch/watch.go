package watch

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
)

// Event is what a watch waits for.
type Event string

const (
	// EventLane fires when an MR enters Watch.Lane from any other lane, or
	// from not being on the board at all.
	EventLane Event = "lane"
	// EventReviewerAdded fires when the user becomes a reviewer of someone
	// else's MR. An MR that leaves draft with the user already a reviewer
	// counts too: that is when the request reaches them.
	EventReviewerAdded Event = "reviewerAdded"
)

// OffBoard is the "from" lane meaning the MR was not on the board.
const OffBoard = "none"

// Watch starts a mission from a template when an MR does something.
type Watch struct {
	// Name identifies the watch in logs, notifications and the mission's
	// trigger. It must be unique.
	Name string `json:"name"`
	// Event is what to wait for.
	Event Event `json:"event"`
	// Lane is the lane an EventLane watch waits for an MR to enter.
	Lane gitlab.Lane `json:"lane,omitempty"`
	// From optionally limits an EventLane watch to MRs coming from these
	// lanes; OffBoard means an MR new to the board.
	From []string `json:"from,omitempty"`
	// Instance and Project optionally limit the watch to one GitLab instance
	// and to projects whose full path is, or is under, one of these.
	Instance string   `json:"instance,omitempty"`
	Projects []string `json:"projects,omitempty"`
	// Template names the prompt template the mission is started from.
	Template string `json:"template"`
	// Operation is the operation, by name or id, the mission belongs to.
	Operation string `json:"operation"`
	// Tool, Model and Effort override the template's own defaults.
	Tool   mission.Tool `json:"tool,omitempty"`
	Model  string       `json:"model,omitempty"`
	Effort string       `json:"effort,omitempty"`
	// Brief leaves the mission in briefing for a human to start, instead of
	// queuing it to start on its own.
	Brief bool `json:"brief,omitempty"`
	// Disabled keeps a watch in the config without it firing.
	Disabled bool `json:"disabled,omitempty"`
}

// Validate checks a watch on its own; whether its template and operation exist
// is checked when it fires, since both can change while the daemon runs.
func (w Watch) Validate() error {
	var errs []error

	if strings.TrimSpace(w.Name) == "" {
		errs = append(errs, errors.New("a watch needs a name"))
	}

	switch w.Event {
	case EventLane:
		if !slices.Contains(gitlab.Lanes, w.Lane) {
			errs = append(errs, fmt.Errorf("lane %q is not one of %s", w.Lane, laneNames()))
		}

		for _, from := range w.From {
			if from != OffBoard && !slices.Contains(gitlab.Lanes, gitlab.Lane(from)) {
				errs = append(errs, fmt.Errorf("from lane %q is not %q or one of %s", from, OffBoard, laneNames()))
			}
		}
	case EventReviewerAdded:
		if w.Lane != "" || len(w.From) > 0 {
			errs = append(errs, fmt.Errorf("%s takes no lane or from", w.Event))
		}
	default:
		errs = append(errs, fmt.Errorf("event %q is not %q or %q", w.Event, EventLane, EventReviewerAdded))
	}

	if strings.TrimSpace(w.Template) == "" {
		errs = append(errs, errors.New("a watch needs a template"))
	}

	if strings.TrimSpace(w.Operation) == "" {
		errs = append(errs, errors.New("a watch needs an operation"))
	}

	if w.Tool != "" && !w.Tool.Valid() {
		errs = append(errs, fmt.Errorf("unknown tool %q", w.Tool))
	}

	if err := errors.Join(errs...); err != nil {
		name := w.Name
		if name == "" {
			name = "(unnamed)"
		}

		return fmt.Errorf("watch %s: %w", name, err)
	}

	return nil
}

func laneNames() string {
	names := make([]string, 0, len(gitlab.Lanes))
	for _, l := range gitlab.Lanes {
		names = append(names, string(l))
	}

	return strings.Join(names, ", ")
}

// Trigger is the key a watch stamps on the missions it starts for an MR. While
// a mission with it is open, the watch does not start another for that MR.
func (w Watch) Trigger(mr gitlab.MR) string {
	return "watch:" + w.Name + ":" + mr.Key()
}

// Fired is one watch matching one MR.
type Fired struct {
	Watch Watch
	MR    gitlab.MR
	// From is the lane the MR came from, OffBoard when it is new.
	From string
}

// Detect compares one instance's board before and after a refresh, as seen by
// user me, and returns every watch that fired.
//
// It is the caller's job to call it only when before is a real baseline: the
// first refresh after a cold start, or one that changes the user, would make
// everything on the board look new.
func Detect(watches []Watch, me string, before, after []gitlab.MR) []Fired {
	prev := make(map[string]gitlab.MR, len(before))
	for _, mr := range before {
		prev[mr.Key()] = mr
	}

	var out []Fired

	for _, mr := range after {
		old, had := prev[mr.Key()]

		from := OffBoard
		if had {
			from = string(old.Lane)
		}

		for _, w := range watches {
			if w.Disabled || !w.scoped(mr) {
				continue
			}

			if w.matches(me, mr, old, had, from) {
				out = append(out, Fired{Watch: w, MR: mr, From: from})
			}
		}
	}

	return out
}

func (w Watch) scoped(mr gitlab.MR) bool {
	if w.Instance != "" && w.Instance != mr.Instance {
		return false
	}

	if len(w.Projects) == 0 {
		return true
	}

	for _, p := range w.Projects {
		p = strings.Trim(p, "/")
		if mr.Project == p || strings.HasPrefix(mr.Project, p+"/") {
			return true
		}
	}

	return false
}

func (w Watch) matches(me string, mr, old gitlab.MR, had bool, from string) bool {
	switch w.Event {
	case EventLane:
		if mr.Lane != w.Lane || from == string(w.Lane) {
			return false
		}

		return len(w.From) == 0 || slices.Contains(w.From, from)
	case EventReviewerAdded:
		if me == "" || mr.Author == me {
			return false
		}

		if _, now := mr.Reviewer(me); !now {
			return false
		}

		if !had {
			return true
		}

		_, before := old.Reviewer(me)

		return !before
	}

	return false
}
