package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justinrush/q/internal/runner"
)

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func mrNode(iid int, author string, draft bool, reviewer, state string) map[string]any {
	interaction := map[string]any{"approved": false}
	if state != "" {
		interaction["reviewState"] = state
	}

	return map[string]any{
		"iid": fmt.Sprint(iid), "title": fmt.Sprintf("MR %d", iid), "webUrl": fmt.Sprintf("https://gl/mr/%d", iid),
		"draft": draft, "createdAt": "2026-11-01T00:00:00Z", "updatedAt": "2026-11-02T00:00:00Z",
		"sourceBranch": "feature", "targetBranch": "main",
		"author":        map[string]any{"username": author},
		"project":       map[string]any{"fullPath": "g/p", "sshUrlToRepo": "git@gl:g/p.git", "httpUrlToRepo": "https://gl/g/p.git"},
		"sourceProject": map[string]any{"fullPath": "g/p"},
		"headPipeline":  map[string]any{"status": "SUCCESS"},
		"reviewers": map[string]any{"nodes": []any{
			map[string]any{"username": reviewer, "mergeRequestInteraction": interaction},
		}},
		"approvedBy":  map[string]any{"nodes": []any{}},
		"discussions": map[string]any{"nodes": []any{}},
	}
}

func page(nodes []any, next string) map[string]any {
	return map[string]any{"data": map[string]any{"currentUser": map[string]any{
		"username": "me",
		"list": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": next != "", "endCursor": next},
			"nodes":    nodes,
		},
	}}}
}

func staticToken(token string) TokenSource {
	return func(context.Context, Instance) (string, error) { return token, nil }
}

func TestFetchPaginatesAndClassifies(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		var out map[string]any

		switch {
		case strings.Contains(req.Query, "authoredMergeRequests") && req.Variables["after"] == nil:
			out = page([]any{mrNode(1, "me", true, "bob", "UNREVIEWED")}, "c1")
		case strings.Contains(req.Query, "authoredMergeRequests"):
			ready := mrNode(169, "me", false, "bob", "APPROVED")
			ready["approved"] = true
			ready["mergeable"] = true
			out = page([]any{mrNode(2, "me", false, "bob", "UNREVIEWED"), ready}, "")
		case strings.Contains(req.Query, "assignedMergeRequests"):
			bot := mrNode(7, "bot", false, "bob", "UNREVIEWED")
			bot["assignees"] = map[string]any{"nodes": []any{map[string]any{"username": "me"}}}
			out = page([]any{bot, mrNode(2, "me", false, "bob", "UNREVIEWED")}, "")
		default:
			out = page([]any{mrNode(3, "alice", false, "me", "UNREVIEWED"), mrNode(4, "alice", true, "me", "")}, "")
		}

		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	c := NewClient(Instance{Name: "work", URL: srv.URL}, staticToken("tok"), srv.Client())

	me, mrs, err := c.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if me != "me" {
		t.Fatalf("me = %q", me)
	}

	lanes := map[int]Lane{}
	for _, mr := range mrs {
		lanes[mr.IID] = mr.Lane

		if mr.Instance != "work" || mr.Project != "g/p" || mr.Pipeline != "success" {
			t.Fatalf("unexpected conversion: %+v", mr)
		}
	}

	want := map[int]Lane{1: LaneDraft, 2: LaneWaiting, 3: LanePQAWaiting, 7: LaneWaiting, 169: LaneRespond}
	if len(lanes) != len(want) {
		t.Fatalf("lanes = %v, want %v", lanes, want)
	}

	for iid, lane := range want {
		if lanes[iid] != lane {
			t.Fatalf("MR %d lane = %q, want %q", iid, lanes[iid], lane)
		}
	}
}

func TestFetchLoadsThreadsPerMR(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		threadsF = map[string]int{}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		switch {
		case strings.Contains(req.Query, "discussions("):
			if strings.Contains(req.Query, "currentUser") {
				t.Errorf("a list query asked for discussions")
			}

			iid := req.Variables["i"].(string)

			mu.Lock()
			threadsF[iid]++
			calls := threadsF[iid]
			mu.Unlock()

			// MR 2 times out once, then answers in two pages.
			if iid == "2" && calls == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{
					map[string]any{"message": "Timeout on DiscussionConnection.nodes"},
				}})

				return
			}

			thread := map[string]any{"resolvable": true, "resolved": false, "notes": map[string]any{"nodes": []any{
				map[string]any{"system": false, "createdAt": "2026-11-03T00:00:00Z", "author": map[string]any{"username": "bob"}},
			}}}
			next := ""

			if iid == "2" && req.Variables["after"] == nil {
				thread = map[string]any{"resolvable": false, "resolved": false, "notes": map[string]any{"nodes": []any{}}}
				next = "d1"
			}

			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"project": map[string]any{"mergeRequest": map[string]any{
				"discussions": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": next != "", "endCursor": next},
					"nodes":    []any{thread},
				},
			}}}})
		case strings.Contains(req.Query, "authoredMergeRequests"):
			_ = json.NewEncoder(w).Encode(page([]any{mrNode(2, "me", false, "bob", "UNREVIEWED")}, ""))
		default:
			// MR 9 is someone else's draft: off the board, so its threads are
			// never fetched.
			_ = json.NewEncoder(w).Encode(page([]any{mrNode(9, "alice", true, "me", "UNREVIEWED")}, ""))
		}
	}))
	defer srv.Close()

	c := NewClient(Instance{Name: "work", URL: srv.URL}, staticToken("tok"), srv.Client())

	_, mrs, err := c.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if len(mrs) != 1 || mrs[0].IID != 2 {
		t.Fatalf("mrs = %+v", mrs)
	}

	if mrs[0].Lane != LaneRespond || len(mrs[0].Discussions) != 2 || mrs[0].OpenThreads() != 1 {
		t.Fatalf("MR 2 = lane %q, %d threads (%d open)", mrs[0].Lane, len(mrs[0].Discussions), mrs[0].OpenThreads())
	}

	if threadsF["9"] != 0 || threadsF["2"] != 3 {
		t.Fatalf("thread fetches = %v, want MR 2 three times (timeout, two pages) and MR 9 never", threadsF)
	}
}

func TestFetchReusesThreadsWhileTheStampHolds(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		resolved = 0
		listed   = []int{1, 2}
		fetches  = map[string]int{}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		mu.Lock()
		defer mu.Unlock()

		switch {
		case strings.Contains(req.Query, "discussions("):
			fetches[req.Variables["i"].(string)]++
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"project": map[string]any{"mergeRequest": map[string]any{
				"discussions": map[string]any{"pageInfo": map[string]any{}, "nodes": []any{}},
			}}}})
		case strings.Contains(req.Query, "authoredMergeRequests"):
			var nodes []any

			for _, iid := range listed {
				n := mrNode(iid, "me", false, "bob", "UNREVIEWED")
				n["userNotesCount"], n["resolvableDiscussionsCount"] = 3, 2
				// Resolving a thread on MR 1 moves only its resolved count:
				// GitLab leaves updatedAt alone.
				if iid == 1 {
					n["resolvedDiscussionsCount"] = resolved
				}

				nodes = append(nodes, n)
			}

			_ = json.NewEncoder(w).Encode(page(nodes, ""))
		default:
			_ = json.NewEncoder(w).Encode(page(nil, ""))
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	c := NewClient(Instance{Name: "work", URL: srv.URL}, staticToken("tok"), srv.Client())
	c.now = func() time.Time { return now }

	fetch := func(want map[string]int) {
		t.Helper()

		if _, _, err := c.Fetch(context.Background()); err != nil {
			t.Fatal(err)
		}

		mu.Lock()
		defer mu.Unlock()

		if fmt.Sprint(fetches) != fmt.Sprint(want) {
			t.Fatalf("thread fetches = %v, want %v", fetches, want)
		}
	}

	fetch(map[string]int{"1": 1, "2": 1})
	fetch(map[string]int{"1": 1, "2": 1}) // nothing moved: all cached

	mu.Lock()
	resolved = 1
	mu.Unlock()
	fetch(map[string]int{"1": 2, "2": 1}) // only MR 1's stamp moved

	now = now.Add(threadsMaxAge)
	fetch(map[string]int{"1": 3, "2": 2}) // too old: everything again

	mu.Lock()
	listed = []int{1}
	mu.Unlock()
	fetch(map[string]int{"1": 3, "2": 2})

	c.threadsMu.Lock()
	defer c.threadsMu.Unlock()

	if len(c.threads) != 1 {
		t.Fatalf("cache holds %d MRs, want only the one still listed", len(c.threads))
	}
}

func TestFetchFallsBackWithoutReviewState(t *testing.T) {
	t.Parallel()

	var withState atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		if strings.Contains(req.Query, "reviewState") {
			withState.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{
				map[string]any{"message": "Field 'reviewState' doesn't exist on type 'UserMergeRequestInteraction'"},
			}})

			return
		}

		_ = json.NewEncoder(w).Encode(page([]any{mrNode(5, "alice", false, "me", "")}, ""))
	}))
	defer srv.Close()

	c := NewClient(Instance{Name: "old", URL: srv.URL}, staticToken("tok"), srv.Client())

	for range 2 {
		_, mrs, err := c.Fetch(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		if len(mrs) != 1 || mrs[0].ReviewStateKnown || mrs[0].Lane != LanePQAWaiting {
			t.Fatalf("mrs = %+v", mrs)
		}
	}

	if got := withState.Load(); got != 1 {
		t.Fatalf("reviewState was tried %d times, want once", got)
	}
}

func TestUnauthorizedRefreshesToken(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	tokens := func(context.Context, Instance) (string, error) {
		if calls.Add(1) == 1 {
			return "stale", nil
		}

		return "fresh", nil
	}

	var mutations atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)

		if !strings.Contains(req.Query, "mergeRequestSetDraft") || req.Variables["p"] != "g/p" || req.Variables["i"] != "7" {
			t.Errorf("unexpected request: %+v", req)
		}

		mutations.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"mergeRequestSetDraft": map[string]any{"errors": []any{}}}})
	}))
	defer srv.Close()

	c := NewClient(Instance{URL: srv.URL}, tokens, srv.Client())
	if err := c.SetDraft(context.Background(), "g/p", 7); err != nil {
		t.Fatal(err)
	}

	if calls.Load() != 2 || mutations.Load() != 1 {
		t.Fatalf("token calls = %d, mutations = %d", calls.Load(), mutations.Load())
	}
}

func TestCloseReportsMutationErrors(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"mergeRequestUpdate": map[string]any{"errors": []any{"nope"}}}})
	}))
	defer srv.Close()

	c := NewClient(Instance{URL: srv.URL}, staticToken("t"), srv.Client())
	if err := c.Close(context.Background(), "g/p", 1); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
}

func TestGlabTokens(t *testing.T) {
	t.Setenv("Q_TEST_GL_TOKEN", "")

	fake := runner.NewFake()
	fake.Expect("/bin/glab config get token --host gl.example.com", "abc\n")

	inst := Instance{URL: "https://gl.example.com", TokenEnv: "Q_TEST_GL_TOKEN"}

	got, err := GlabTokens(fake, "/bin/glab")(context.Background(), inst)
	if err != nil || got != "abc" {
		t.Fatalf("token = %q, %v", got, err)
	}

	t.Setenv("Q_TEST_GL_TOKEN", "env")

	got, err = GlabTokens(fake, "/bin/glab")(context.Background(), inst)
	if err != nil || got != "env" {
		t.Fatalf("token = %q, %v", got, err)
	}
}
