// Package gitlab reads the merge requests the user is involved in from one or
// more GitLab instances and sorts them into the lanes of the MR board.
//
// It talks to GitLab's GraphQL API directly over HTTP. One paginated query per
// list (authored, review requested) returns every MR with its reviewers, their
// review state, approvals and discussions, which is what classification needs;
// REST would need a discussions call per MR. Credentials are borrowed from glab
// so no token has to live in q's configuration.
package gitlab

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultRefresh is how often an instance is polled when its config says nothing.
const DefaultRefresh = 5 * time.Minute

// Instance is one configured GitLab server.
type Instance struct {
	// Name is the alias shown on cards, e.g. "work".
	Name string `json:"name"`
	// URL is the server root, e.g. https://gitlab.example.com.
	URL string `json:"url"`
	// Refresh is how often the daemon polls it.
	Refresh time.Duration `json:"refresh"`
	// TokenEnv optionally names an environment variable holding a token. When
	// it is empty, or the variable is, glab's stored token for the host is used.
	TokenEnv string `json:"tokenEnv,omitempty"`
}

// Interval is the refresh period, falling back to the default.
func (i Instance) Interval() time.Duration {
	if i.Refresh > 0 {
		return i.Refresh
	}

	return DefaultRefresh
}

// Host is the URL's host, which is what glab keys its credentials by.
func (i Instance) Host() string {
	u, err := url.Parse(i.BaseURL())
	if err != nil || u.Host == "" {
		return strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(i.URL, "https://"), "http://"), "/")
	}

	return u.Host
}

// BaseURL is the URL with a scheme and without a trailing slash.
func (i Instance) BaseURL() string {
	u := strings.TrimRight(strings.TrimSpace(i.URL), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "https://" + u
	}

	return u
}

// Lane is a column of the MR board.
type Lane string

// The lanes, in board order.
const (
	LaneDraft      Lane = "draft"
	LaneWaiting    Lane = "waiting"
	LaneRespond    Lane = "respond"
	LanePQAWaiting Lane = "pqa:waiting"
	LanePQADone    Lane = "pqa:done"
)

// Lanes lists every lane in board order.
var Lanes = []Lane{LaneDraft, LaneWaiting, LaneRespond, LanePQAWaiting, LanePQADone}

// ReviewState is a reviewer's state on an MR as GitLab reports it.
type ReviewState string

// The review states q distinguishes. GitLab has others; they are treated as
// "has looked at it".
const (
	ReviewUnknown          ReviewState = ""
	ReviewUnreviewed       ReviewState = "UNREVIEWED"
	ReviewStarted          ReviewState = "REVIEW_STARTED"
	ReviewReviewed         ReviewState = "REVIEWED"
	ReviewRequestedChanges ReviewState = "REQUESTED_CHANGES"
	ReviewApproved         ReviewState = "APPROVED"
)

// Reviewer is one reviewer of an MR.
type Reviewer struct {
	Username string      `json:"username"`
	State    ReviewState `json:"state,omitempty"`
	Approved bool        `json:"approved,omitempty"`
}

// Note is one comment in a discussion.
type Note struct {
	Author    string    `json:"author"`
	System    bool      `json:"system,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Discussion is a thread on an MR.
type Discussion struct {
	Resolvable bool   `json:"resolvable,omitempty"`
	Resolved   bool   `json:"resolved,omitempty"`
	Notes      []Note `json:"notes,omitempty"`
}

// LastHuman returns the author of the last non-system note, or "".
func (d Discussion) LastHuman() string {
	for i := len(d.Notes) - 1; i >= 0; i-- {
		if !d.Notes[i].System {
			return d.Notes[i].Author
		}
	}

	return ""
}

// Has reports whether user wrote any non-system note in the thread.
func (d Discussion) Has(user string) bool {
	for _, n := range d.Notes {
		if !n.System && n.Author == user {
			return true
		}
	}

	return false
}

// Open reports whether the thread is an unresolved, resolvable one.
func (d Discussion) Open() bool { return d.Resolvable && !d.Resolved }

// MR is one open merge request.
type MR struct {
	// Instance is the alias of the GitLab it lives on.
	Instance string `json:"instance"`
	// Project is the target project's full path, e.g. group/proj.
	Project string `json:"project"`
	// SourceProject is the source project's full path; it differs from Project
	// for an MR from a fork.
	SourceProject string    `json:"sourceProject,omitempty"`
	IID           int       `json:"iid"`
	Title         string    `json:"title"`
	WebURL        string    `json:"webUrl"`
	ReadyToMerge  bool      `json:"readyToMerge,omitempty"`
	Draft         bool      `json:"draft,omitempty"`
	Author        string    `json:"author"`
	SourceBranch  string    `json:"sourceBranch"`
	TargetBranch  string    `json:"targetBranch"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// SSHURL and HTTPURL are the target project's clone URLs.
	SSHURL   string `json:"sshUrl,omitempty"`
	HTTPURL  string `json:"httpUrl,omitempty"`
	Pipeline string `json:"pipeline,omitempty"`
	// ReviewStateKnown is false on a GitLab too old to report review states.
	ReviewStateKnown bool         `json:"reviewStateKnown,omitempty"`
	Assignees        []string     `json:"assignees,omitempty"`
	Reviewers        []Reviewer   `json:"reviewers,omitempty"`
	ApprovedBy       []string     `json:"approvedBy,omitempty"`
	Discussions      []Discussion `json:"discussions,omitempty"`

	// Lane is where the MR sits on the board, filled by Classify.
	Lane Lane `json:"lane"`
	// LocalPath is a local checkout of the project, when one was found.
	LocalPath string `json:"localPath,omitempty"`

	// threadsStamp decides whether the client can reuse its cached threads.
	threadsStamp string
}

// Key identifies an MR across instances.
func (m MR) Key() string {
	return m.Instance + "/" + m.Project + "!" + strconv.Itoa(m.IID)
}

// Ref is the short "group/proj!12" form.
func (m MR) Ref() string { return m.Project + "!" + strconv.Itoa(m.IID) }

// Fork reports whether the MR comes from a different project than it targets.
func (m MR) Fork() bool { return m.SourceProject != "" && m.SourceProject != m.Project }

// OpenThreads counts the unresolved threads.
func (m MR) OpenThreads() int {
	n := 0

	for _, d := range m.Discussions {
		if d.Open() {
			n++
		}
	}

	return n
}

// ApprovedByUser reports whether user approved the MR.
func (m MR) ApprovedByUser(user string) bool {
	for _, a := range m.ApprovedBy {
		if a == user {
			return true
		}
	}

	for _, r := range m.Reviewers {
		if r.Username == user && (r.Approved || r.State == ReviewApproved) {
			return true
		}
	}

	return false
}

// AssignedTo reports whether user is one of the MR's assignees.
func (m MR) AssignedTo(user string) bool {
	return user != "" && slices.Contains(m.Assignees, user)
}

// Reviewer returns user's reviewer entry, if they are one.
func (m MR) Reviewer(user string) (Reviewer, bool) {
	for _, r := range m.Reviewers {
		if r.Username == user {
			return r, true
		}
	}

	return Reviewer{}, false
}
