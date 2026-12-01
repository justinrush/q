package api

import (
	"context"
	"net/http"
	"time"

	"github.com/justinrush/q/internal/gitlab"
)

// GitLabTimeout bounds a request that talks to GitLab before it answers: an MR
// action is followed by a refresh of its instance, so the card has moved by the
// time the board hears back.
const GitLabTimeout = 2 * time.Minute

// GitLabStats is how long an instance's refreshes take, so the polling interval
// can be tightened or loosened with evidence.
type GitLabStats struct {
	// Runs and Failures count refreshes since the stats began.
	Runs     int `json:"runs"`
	Failures int `json:"failures"`
	// LastStart is when the last refresh began, and LastSuccess when one last
	// worked.
	LastStart   time.Time `json:"lastStart,omitzero"`
	LastSuccess time.Time `json:"lastSuccess,omitzero"`
	// LastDuration and the rest summarize the recent refreshes (up to the last
	// fifty).
	LastDuration time.Duration `json:"lastDuration"`
	Avg          time.Duration `json:"avg"`
	P50          time.Duration `json:"p50"`
	P95          time.Duration `json:"p95"`
	Max          time.Duration `json:"max"`
	Samples      int           `json:"samples"`
	LastError    string        `json:"lastError,omitempty"`
}

// GitLabInstanceStatus is one configured instance and how polling it is going.
type GitLabInstanceStatus struct {
	Name    string        `json:"name"`
	URL     string        `json:"url"`
	Refresh time.Duration `json:"refresh"`
	// User is who the token belongs to, empty until the first refresh lands.
	User       string      `json:"user,omitempty"`
	Refreshing bool        `json:"refreshing,omitempty"`
	Stats      GitLabStats `json:"stats"`
}

// GitLabState is everything the MR board shows.
type GitLabState struct {
	Instances []GitLabInstanceStatus `json:"instances"`
	MRs       []gitlab.MR            `json:"mrs"`
}

// GitLabRefreshRequest asks for an immediate refresh, of one instance or all.
type GitLabRefreshRequest struct {
	Instance string `json:"instance,omitempty"`
}

// GitLabMRRequest names one MR to act on.
type GitLabMRRequest struct {
	Instance string `json:"instance"`
	Project  string `json:"project"`
	IID      int    `json:"iid"`
}

// GitLab returns the MR board's state.
func (c *Client) GitLab(ctx context.Context) (GitLabState, error) {
	return get[GitLabState](ctx, c, "/v1/gitlab")
}

// RefreshGitLab asks the daemon to poll now. It returns at once; the new state
// arrives as an event.
func (c *Client) RefreshGitLab(ctx context.Context, instance string) error {
	_, err := send[struct{}](ctx, c, http.MethodPost, "/v1/gitlab/refresh", GitLabRefreshRequest{Instance: instance})

	return err
}

// CloseMR closes an MR and returns the refreshed state.
func (c *Client) CloseMR(ctx context.Context, req GitLabMRRequest) (GitLabState, error) {
	return sendWithin[GitLabState](ctx, c, http.MethodPost, "/v1/gitlab/close", req, GitLabTimeout)
}

// DraftMR marks an MR as a draft and returns the refreshed state.
func (c *Client) DraftMR(ctx context.Context, req GitLabMRRequest) (GitLabState, error) {
	return sendWithin[GitLabState](ctx, c, http.MethodPost, "/v1/gitlab/draft", req, GitLabTimeout)
}
