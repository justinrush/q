package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/justinrush/q/internal/runner"
)

// ErrUnauthorized reports that GitLab rejected the token.
var ErrUnauthorized = errors.New("gitlab rejected the token")

// TokenSource finds the token for an instance.
type TokenSource func(ctx context.Context, inst Instance) (string, error)

// GlabTokens resolves tokens from the instance's tokenEnv, then from glab's
// stored credentials for the host. glabBin may be empty, in which case only
// tokenEnv is consulted.
func GlabTokens(run runner.Runner, glabBin string) TokenSource {
	return func(ctx context.Context, inst Instance) (string, error) {
		if inst.TokenEnv != "" {
			if v := strings.TrimSpace(os.Getenv(inst.TokenEnv)); v != "" {
				return v, nil
			}
		}

		if glabBin == "" || run == nil {
			return "", fmt.Errorf("no token for %s: set tokenEnv or install glab and run `glab auth login --hostname %s`", inst.Host(), inst.Host())
		}

		res, err := run.Run(ctx, runner.Spec{
			Name:    glabBin,
			Args:    []string{"config", "get", "token", "--host", inst.Host()},
			Timeout: 10 * time.Second,
		})
		if err != nil {
			return "", fmt.Errorf("reading glab's token for %s: %w", inst.Host(), err)
		}

		token := res.Out()
		if token == "" {
			return "", fmt.Errorf("glab has no token for %s: run `glab auth login --hostname %s`", inst.Host(), inst.Host())
		}

		return token, nil
	}
}

// Client talks to one GitLab instance.
type Client struct {
	inst   Instance
	http   *http.Client
	tokens TokenSource

	mu    sync.Mutex
	token string
	// noReviewState is set once the server has rejected reviewState, so later
	// polls do not pay for the failed attempt again.
	noReviewState bool
	// pageSize shrinks when the server says a query is too complex or timed out.
	pageSize int

	// threads is each MR's threads from the last good refresh, keyed by MR.
	threadsMu sync.Mutex
	threads   map[string]threadsEntry
	now       func() time.Time
}

// threadsEntry is one MR's cached threads and the stamp they were fetched at.
type threadsEntry struct {
	stamp       string
	fetched     time.Time
	discussions []Discussion
}

// threadsMaxAge bounds how long cached threads are trusted while the stamp
// holds still. The stamp misses a reply deleted and another posted inside
// GitLab's one-minute touch throttle, which leaves the counts and updatedAt
// as they were; this is the backstop for that.
const threadsMaxAge = 30 * time.Minute

// NewClient returns a client for inst. A nil httpClient uses a default with a
// timeout.
func NewClient(inst Instance, tokens TokenSource, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}

	return &Client{inst: inst, http: httpClient, tokens: tokens, pageSize: 50, now: time.Now}
}

// Instance returns the instance this client talks to.
func (c *Client) Instance() Instance { return c.inst }

// gqlError is one entry of a GraphQL errors array.
type gqlError struct {
	Message string `json:"message"`
}

// gqlErrors is a GraphQL-level failure.
type gqlErrors []gqlError

func (e gqlErrors) Error() string {
	msgs := make([]string, 0, len(e))
	for _, m := range e {
		msgs = append(msgs, m.Message)
	}

	return "gitlab graphql: " + strings.Join(msgs, "; ")
}

func (e gqlErrors) mentions(s string) bool {
	for _, m := range e {
		if strings.Contains(strings.ToLower(m.Message), strings.ToLower(s)) {
			return true
		}
	}

	return false
}

// graphql runs one query, retrying once with a fresh token on a 401.
func (c *Client) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	err := c.graphqlOnce(ctx, query, vars, out)
	if errors.Is(err, ErrUnauthorized) {
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()

		err = c.graphqlOnce(ctx, query, vars, out)
	}

	return err
}

func (c *Client) currentToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.token != "" {
		return c.token, nil
	}

	if c.tokens == nil {
		return "", errors.New("no token source")
	}

	token, err := c.tokens(ctx, c.inst)
	if err != nil {
		return "", err
	}

	c.token = token

	return token, nil
}

func (c *Client) graphqlOnce(ctx context.Context, query string, vars map[string]any, out any) error {
	token, err := c.currentToken(ctx)
	if err != nil {
		return err
	}

	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.inst.BaseURL()+"/api/graphql", bytes.NewReader(body))
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("querying %s: %w", c.inst.Host(), err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("reading %s response: %w", c.inst.Host(), err)
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w (%s: HTTP %d)", ErrUnauthorized, c.inst.Host(), resp.StatusCode)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d: %s", c.inst.Host(), resp.StatusCode, truncate(string(data), 200))
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors gqlErrors       `json:"errors"`
	}

	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("decoding %s response: %w", c.inst.Host(), err)
	}

	if len(envelope.Errors) > 0 {
		return envelope.Errors
	}

	if out == nil {
		return nil
	}

	return json.Unmarshal(envelope.Data, out)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}

	return s[:n] + "…"
}

// mrFields is the fragment every list query asks for. %s is where the review
// state goes, left out on servers that do not know it.
//
// Discussions are deliberately not here: resolving every note's author across
// a page of MRs is slow enough on a busy instance (12-17s for 20 MRs on
// Cloudlab) that some pages overrun GitLab's per-request GraphQL timeout and
// fail the whole refresh. They are fetched per MR by discussionsQuery instead.
const mrFields = `
fragment mr on MergeRequest {
  iid title webUrl draft createdAt updatedAt sourceBranch targetBranch approved mergeable
  userNotesCount resolvableDiscussionsCount resolvedDiscussionsCount
  author { username }
  assignees { nodes { username } }
  project { fullPath sshUrlToRepo httpUrlToRepo }
  sourceProject { fullPath }
  headPipeline { status }
  reviewers { nodes { username mergeRequestInteraction { approved %s } } }
  approvedBy { nodes { username } }
}`

// discussionsQuery pages through one MR's threads.
const discussionsQuery = `
query($p: ID!, $i: String!, $after: String) {
  project(fullPath: $p) {
    mergeRequest(iid: $i) {
      discussions(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes { resolvable resolved
          notes(first: 50) { nodes { system createdAt author { username } } } }
      }
    }
  }
}`

// discussionWorkers bounds how many MRs' threads are fetched at once.
const discussionWorkers = 4

const listQuery = `
query($first: Int!, $after: String) {
  currentUser {
    username
    %s(state: opened, first: $first, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes { ...mr }
    }
  }
}`

type wireUser struct {
	Username string `json:"username"`
}

type wireMR struct {
	Approved     bool      `json:"approved"`
	Mergeable    bool      `json:"mergeable"`
	IID          string    `json:"iid"`
	Title        string    `json:"title"`
	WebURL       string    `json:"webUrl"`
	Draft        bool      `json:"draft"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	UserNotes    int       `json:"userNotesCount"`
	Resolvable   int       `json:"resolvableDiscussionsCount"`
	Resolved     int       `json:"resolvedDiscussionsCount"`
	SourceBranch string    `json:"sourceBranch"`
	TargetBranch string    `json:"targetBranch"`
	Author       *wireUser `json:"author"`
	Assignees    struct {
		Nodes []wireUser `json:"nodes"`
	} `json:"assignees"`
	Project      *struct {
		FullPath      string `json:"fullPath"`
		SSHURLToRepo  string `json:"sshUrlToRepo"`
		HTTPURLToRepo string `json:"httpUrlToRepo"`
	} `json:"project"`
	SourceProject *struct {
		FullPath string `json:"fullPath"`
	} `json:"sourceProject"`
	HeadPipeline *struct {
		Status string `json:"status"`
	} `json:"headPipeline"`
	Reviewers struct {
		Nodes []struct {
			Username    string `json:"username"`
			Interaction *struct {
				Approved    bool   `json:"approved"`
				ReviewState string `json:"reviewState"`
			} `json:"mergeRequestInteraction"`
		} `json:"nodes"`
	} `json:"reviewers"`
	ApprovedBy struct {
		Nodes []wireUser `json:"nodes"`
	} `json:"approvedBy"`
}

type wireDiscussion struct {
	Resolvable bool `json:"resolvable"`
	Resolved   bool `json:"resolved"`
	Notes      struct {
		Nodes []struct {
			System    bool      `json:"system"`
			CreatedAt time.Time `json:"createdAt"`
			Author    *wireUser `json:"author"`
		} `json:"nodes"`
	} `json:"notes"`
}

type discussionsPage struct {
	Project *struct {
		MergeRequest *struct {
			Discussions struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []wireDiscussion `json:"nodes"`
			} `json:"discussions"`
		} `json:"mergeRequest"`
	} `json:"project"`
}

type listPage struct {
	CurrentUser *struct {
		Username string `json:"username"`
		List     *struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []wireMR `json:"nodes"`
		} `json:"list"`
	} `json:"currentUser"`
}

// Fetch returns the current user and every open MR they authored, are assigned
// to or were asked to review, deduplicated and classified. MRs that belong in no lane are left out.
func (c *Client) Fetch(ctx context.Context) (string, []MR, error) {
	me, authored, err := c.list(ctx, "authoredMergeRequests")
	if err != nil {
		return "", nil, err
	}

	_, reviewing, err := c.list(ctx, "reviewRequestedMergeRequests")
	if err != nil {
		return "", nil, err
	}

	_, assigned, err := c.list(ctx, "assignedMergeRequests")
	if err != nil {
		return "", nil, err
	}

	seen := map[string]bool{}

	var out []MR

	for _, mr := range slices.Concat(authored, reviewing, assigned) {
		if seen[mr.Key()] {
			continue
		}

		seen[mr.Key()] = true

		// Classify only drops MRs on facts the list already has, so the ones it
		// would drop never pay for their threads.
		if _, ok := Classify(me, mr); !ok {
			continue
		}

		out = append(out, mr)
	}

	if err := c.fillDiscussions(ctx, out); err != nil {
		return "", nil, err
	}

	for i := range out {
		out[i].Lane, _ = Classify(me, out[i])
	}

	return me, out, nil
}

// fillDiscussions gives every MR its threads, a few MRs at a time, reusing
// the last fetch's threads for an MR whose stamp has not moved. The cache is
// replaced only when every MR has its threads, so it holds exactly the MRs of
// the last good refresh.
func (c *Client) fillDiscussions(ctx context.Context, mrs []MR) error {
	c.threadsMu.Lock()
	prev := c.threads
	c.threadsMu.Unlock()

	now := c.now()
	next := make(map[string]threadsEntry, len(mrs))

	var nextMu sync.Mutex

	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(discussionWorkers)

	for i := range mrs {
		key := mrs[i].Key()

		if e, ok := prev[key]; ok && e.stamp == mrs[i].threadsStamp && now.Sub(e.fetched) < threadsMaxAge {
			mrs[i].Discussions = e.discussions

			nextMu.Lock()
			next[key] = e
			nextMu.Unlock()

			continue
		}

		g.Go(func() error {
			d, err := c.discussions(ctx, mrs[i].Project, mrs[i].IID)
			if err != nil {
				return fmt.Errorf("threads of %s: %w", mrs[i].Ref(), err)
			}

			mrs[i].Discussions = d

			nextMu.Lock()
			next[key] = threadsEntry{stamp: mrs[i].threadsStamp, fetched: now, discussions: d}
			nextMu.Unlock()

			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return err
	}

	c.threadsMu.Lock()
	c.threads = next
	c.threadsMu.Unlock()

	return nil
}

// discussions pages through one MR's threads. A GraphQL timeout is retried
// once, since a single slow MR should not cost the whole refresh.
func (c *Client) discussions(ctx context.Context, project string, iid int) ([]Discussion, error) {
	var (
		out     []Discussion
		after   any
		retried bool
	)

	for {
		var page discussionsPage

		err := c.graphql(ctx, discussionsQuery, map[string]any{"p": project, "i": strconv.Itoa(iid), "after": after}, &page)

		var gerr gqlErrors
		if errors.As(err, &gerr) && gerr.mentions("timeout") && !retried {
			retried = true

			continue
		}

		if err != nil {
			return nil, err
		}

		if page.Project == nil || page.Project.MergeRequest == nil {
			return out, nil
		}

		conn := page.Project.MergeRequest.Discussions
		for _, d := range conn.Nodes {
			out = append(out, convertDiscussion(d))
		}

		if !conn.PageInfo.HasNextPage || conn.PageInfo.EndCursor == "" {
			return out, nil
		}

		after = conn.PageInfo.EndCursor
	}
}

// threadsStamp is what has to hold still for an MR's cached threads to be
// reused. updatedAt alone is not enough: GitLab touches an MR at most once a
// minute for a new note (ThrottledTouch), and resolving or unresolving a
// thread writes the notes with update_all, which never touches the MR unless
// it was the last open thread. The counts cover both: a reply moves
// userNotesCount, a resolve or unresolve moves resolvedDiscussionsCount.
func threadsStamp(w wireMR) string {
	return fmt.Sprintf("%s/%d/%d/%d", w.UpdatedAt.UTC().Format(time.RFC3339Nano), w.UserNotes, w.Resolvable, w.Resolved)
}

func convertDiscussion(d wireDiscussion) Discussion {
	disc := Discussion{Resolvable: d.Resolvable, Resolved: d.Resolved}

	for _, n := range d.Notes.Nodes {
		note := Note{System: n.System, CreatedAt: n.CreatedAt}
		if n.Author != nil {
			note.Author = n.Author.Username
		}

		disc.Notes = append(disc.Notes, note)
	}

	return disc
}

// list pages through one of the current user's MR connections.
func (c *Client) list(ctx context.Context, field string) (string, []MR, error) {
	var (
		me    string
		out   []MR
		after any
	)

	for {
		c.mu.Lock()
		noState, first := c.noReviewState, c.pageSize
		c.mu.Unlock()

		stateField := "reviewState"
		if noState {
			stateField = ""
		}

		query := fmt.Sprintf(listQuery, "list: "+field) + fmt.Sprintf(mrFields, stateField)

		var page listPage

		err := c.graphql(ctx, query, map[string]any{"first": first, "after": after}, &page)

		var gerr gqlErrors
		if errors.As(err, &gerr) {
			switch {
			case !noState && gerr.mentions("reviewState"):
				c.mu.Lock()
				c.noReviewState = true
				c.mu.Unlock()

				continue
			case (gerr.mentions("complexity") || gerr.mentions("timeout")) && first > 1:
				c.mu.Lock()
				c.pageSize = max(first/2, 1)
				c.mu.Unlock()

				continue
			}
		}

		if err != nil {
			return "", nil, err
		}

		if page.CurrentUser == nil {
			return "", nil, fmt.Errorf("%s: no current user (is the token valid?)", c.inst.Host())
		}

		me = page.CurrentUser.Username

		if page.CurrentUser.List == nil {
			return me, out, nil
		}

		for _, w := range page.CurrentUser.List.Nodes {
			out = append(out, c.convert(w, !noState))
		}

		if !page.CurrentUser.List.PageInfo.HasNextPage || page.CurrentUser.List.PageInfo.EndCursor == "" {
			return me, out, nil
		}

		after = page.CurrentUser.List.PageInfo.EndCursor
	}
}

func (c *Client) convert(w wireMR, stateKnown bool) MR {
	iid, _ := strconv.Atoi(w.IID)

	mr := MR{
		Instance:         c.inst.Name,
		IID:              iid,
		Title:            w.Title,
		WebURL:           w.WebURL,
		Draft:            w.Draft,
		ReadyToMerge:     w.Approved && w.Mergeable,
		SourceBranch:     w.SourceBranch,
		TargetBranch:     w.TargetBranch,
		CreatedAt:        w.CreatedAt,
		UpdatedAt:        w.UpdatedAt,
		ReviewStateKnown: stateKnown,
		threadsStamp:     threadsStamp(w),
	}

	if w.Author != nil {
		mr.Author = w.Author.Username
	}

	if w.Project != nil {
		mr.Project = w.Project.FullPath
		mr.SSHURL = w.Project.SSHURLToRepo
		mr.HTTPURL = w.Project.HTTPURLToRepo
	}

	if w.SourceProject != nil {
		mr.SourceProject = w.SourceProject.FullPath
	}

	if w.HeadPipeline != nil {
		mr.Pipeline = strings.ToLower(w.HeadPipeline.Status)
	}

	for _, a := range w.Assignees.Nodes {
		mr.Assignees = append(mr.Assignees, a.Username)
	}

	for _, r := range w.Reviewers.Nodes {
		rv := Reviewer{Username: r.Username}
		if r.Interaction != nil {
			rv.Approved = r.Interaction.Approved
			rv.State = ReviewState(r.Interaction.ReviewState)
		}

		mr.Reviewers = append(mr.Reviewers, rv)
	}

	for _, a := range w.ApprovedBy.Nodes {
		mr.ApprovedBy = append(mr.ApprovedBy, a.Username)
	}

	return mr
}

// mutationResult is the shape shared by the MR mutations.
type mutationResult struct {
	Errors []string `json:"errors"`
}

// Close closes an MR.
func (c *Client) Close(ctx context.Context, project string, iid int) error {
	const q = `mutation($p: ID!, $i: String!) {
  mergeRequestUpdate(input: {projectPath: $p, iid: $i, state: CLOSED}) { errors }
}`

	var out struct {
		Result mutationResult `json:"mergeRequestUpdate"`
	}

	return c.mutate(ctx, q, project, iid, &out, &out.Result)
}

// SetDraft marks an MR as a draft.
func (c *Client) SetDraft(ctx context.Context, project string, iid int) error {
	const q = `mutation($p: ID!, $i: String!) {
  mergeRequestSetDraft(input: {projectPath: $p, iid: $i, draft: true}) { errors }
}`

	var out struct {
		Result mutationResult `json:"mergeRequestSetDraft"`
	}

	return c.mutate(ctx, q, project, iid, &out, &out.Result)
}

func (c *Client) mutate(ctx context.Context, q, project string, iid int, out any, result *mutationResult) error {
	if err := c.graphql(ctx, q, map[string]any{"p": project, "i": strconv.Itoa(iid)}, out); err != nil {
		return err
	}

	if len(result.Errors) > 0 {
		return fmt.Errorf("gitlab: %s", strings.Join(result.Errors, "; "))
	}

	return nil
}
