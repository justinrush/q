package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/gitlab"
)

type fakeGitLab struct {
	inst gitlab.Instance

	mu      sync.Mutex
	mrs     []gitlab.MR
	err     error
	fetches int
	closed  []int
	drafted []int
}

func (f *fakeGitLab) Instance() gitlab.Instance { return f.inst }

func (f *fakeGitLab) Fetch(context.Context) (string, []gitlab.MR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fetches++

	return "me", append([]gitlab.MR(nil), f.mrs...), f.err
}

func (f *fakeGitLab) Close(_ context.Context, _ string, iid int) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closed = append(f.closed, iid)
	f.mrs = slicesDeleteIID(f.mrs, iid)

	return nil
}

func (f *fakeGitLab) SetDraft(_ context.Context, _ string, iid int) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.drafted = append(f.drafted, iid)

	for i := range f.mrs {
		if f.mrs[i].IID == iid {
			f.mrs[i].Draft = true
			f.mrs[i].Lane = gitlab.LaneDraft
		}
	}

	return nil
}

func slicesDeleteIID(mrs []gitlab.MR, iid int) []gitlab.MR {
	out := mrs[:0]

	for _, mr := range mrs {
		if mr.IID != iid {
			out = append(out, mr)
		}
	}

	return out
}

type urlLocator map[string]string

func (l urlLocator) Locate(_ context.Context, url string) (string, bool) {
	p, ok := l[url]

	return p, ok
}

func (urlLocator) OriginURL(context.Context, string) (string, error) { return "", nil }

func TestGitLabRefreshRecordsStateAndStats(t *testing.T) {
	src := &fakeGitLab{
		inst: gitlab.Instance{Name: "work", URL: "https://gl"},
		mrs: []gitlab.MR{
			{Project: "g/p", IID: 1, Lane: gitlab.LaneWaiting, SSHURL: "git@gl:g/p.git"},
			{Project: "g/p", IID: 2, Lane: gitlab.LanePQADone},
		},
	}

	svc := newTestService(t)
	svc.apply(WithGitLab(src), WithLocator(urlLocator{"gl/g/p": "/src/p"}))

	_, frames := svc.hub.Subscribe()

	inst, _ := svc.gitlab.get("work")
	svc.refreshGitLab(context.Background(), inst)

	state := svc.GitLabState()
	if len(state.MRs) != 2 || state.Instances[0].User != "me" {
		t.Fatalf("state = %+v", state)
	}

	if state.MRs[0].Instance != "work" {
		t.Fatalf("instance not stamped: %+v", state.MRs[0])
	}

	paths := map[int]string{}
	for _, mr := range state.MRs {
		paths[mr.IID] = mr.LocalPath
	}

	if paths[1] != "/src/p" || paths[2] != "" {
		t.Fatalf("local paths = %v", paths)
	}

	if st := state.Instances[0].Stats; st.Runs != 1 || st.Samples != 1 || st.LastSuccess.IsZero() {
		t.Fatalf("stats = %+v", st)
	}

	select {
	case frame := <-frames:
		if !strings.Contains(string(frame), "event: "+api.EventGitLab) {
			t.Fatalf("frame = %s", frame)
		}
	default:
		t.Fatal("no event broadcast")
	}

	// A merged MR stops being returned and falls off the board; a failure keeps
	// the last answer and records the error.
	src.mrs = src.mrs[:1]
	svc.refreshGitLab(context.Background(), inst)

	if got := len(svc.GitLabState().MRs); got != 1 {
		t.Fatalf("MRs after merge = %d", got)
	}

	src.err = errors.New("boom")
	svc.refreshGitLab(context.Background(), inst)

	state = svc.GitLabState()
	if st := state.Instances[0].Stats; st.Runs != 3 || st.Failures != 1 || st.LastError != "boom" || len(state.MRs) != 1 {
		t.Fatalf("after failure: stats = %+v, mrs = %d", st, len(state.MRs))
	}
}

func TestGitLabCacheRoundTrips(t *testing.T) {
	src := &fakeGitLab{inst: gitlab.Instance{Name: "work", URL: "https://gl"}, mrs: []gitlab.MR{{Project: "g/p", IID: 9}}}

	svc := newTestService(t)
	svc.apply(WithGitLab(src))

	inst, _ := svc.gitlab.get("work")
	svc.refreshGitLab(context.Background(), inst)

	again := NewService(svc.store, NewHub(), svc.dirs, WithGitLab(&fakeGitLab{inst: src.inst}))
	again.loadGitLabCache()

	state := again.GitLabState()
	if len(state.MRs) != 1 || state.MRs[0].IID != 9 || state.Instances[0].Stats.Runs != 1 {
		t.Fatalf("restored state = %+v", state)
	}

	// A changed URL means a different server, whose old answer is not trusted.
	moved := NewService(svc.store, NewHub(), svc.dirs,
		WithGitLab(&fakeGitLab{inst: gitlab.Instance{Name: "work", URL: "https://other"}}))
	moved.loadGitLabCache()

	if got := len(moved.GitLabState().MRs); got != 0 {
		t.Fatalf("cache for a moved instance restored %d MRs", got)
	}
}

func TestGitLabActionsRefresh(t *testing.T) {
	src := &fakeGitLab{
		inst: gitlab.Instance{Name: "work", URL: "https://gl"},
		mrs:  []gitlab.MR{{Project: "g/p", IID: 1, Lane: gitlab.LaneWaiting}, {Project: "g/p", IID: 2, Lane: gitlab.LaneWaiting}},
	}

	svc := newTestService(t)
	svc.apply(WithGitLab(src))

	state, err := svc.DraftMR(context.Background(), api.GitLabMRRequest{Instance: "work", Project: "g/p", IID: 1})
	if err != nil {
		t.Fatal(err)
	}

	lanes := map[int]gitlab.Lane{}
	for _, mr := range state.MRs {
		lanes[mr.IID] = mr.Lane
	}

	if lanes[1] != gitlab.LaneDraft {
		t.Fatalf("lanes after draft = %v", lanes)
	}

	state, err = svc.CloseMR(context.Background(), api.GitLabMRRequest{Instance: "work", Project: "g/p", IID: 2})
	if err != nil {
		t.Fatal(err)
	}

	if len(state.MRs) != 1 || len(src.closed) != 1 {
		t.Fatalf("after close: %+v", state.MRs)
	}

	if _, err := svc.CloseMR(context.Background(), api.GitLabMRRequest{Instance: "nope", Project: "g/p", IID: 1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown instance err = %v", err)
	}
}

func TestPercentile(t *testing.T) {
	t.Parallel()

	var st api.GitLabStats

	var durations []time.Duration
	for i := 1; i <= 20; i++ {
		durations = append(durations, time.Duration(i)*time.Second)
	}

	summarize(&st, durations)

	if st.P50 != 10*time.Second || st.P95 != 19*time.Second || st.Max != 20*time.Second || st.Avg != 10500*time.Millisecond {
		t.Fatalf("stats = %+v", st)
	}
}
