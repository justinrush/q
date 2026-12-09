package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/notify"
	"github.com/justinrush/q/internal/watch"
)

// watchHarness is a service polling one fake instance, with one operation and
// a watch config the test can change between refreshes.
type watchHarness struct {
	svc  *Service
	src  *fakeGitLab
	inst *mrInstance
	cfg  WatchConfig
	err  error
}

func newWatchHarness(t *testing.T) *watchHarness {
	t.Helper()

	h := &watchHarness{src: &fakeGitLab{inst: gitlab.Instance{Name: "work", URL: "https://gl"}}}
	h.svc = newTestService(t)

	store, err := notify.Open(filepath.Join(t.TempDir(), "notifications.json"))
	if err != nil {
		t.Fatal(err)
	}

	op := seedOperation(t, h.svc)
	h.cfg = WatchConfig{
		DefaultTool: mission.ToolCodex,
		Templates: []watch.Template{
			{
				Name: "pqa", Prompt: "Address feedback on {ref}", Repos: []string{"/src/web"},
				Tool: mission.ToolClaude, Model: "opus", Effort: "high",
			},
			{Name: "review", Prompt: "Review {ref}"},
		},
		Watches: []watch.Watch{
			{Name: "respond", Event: watch.EventLane, Lane: gitlab.LaneRespond, Template: "pqa", Operation: op.Name},
			{Name: "asked", Event: watch.EventReviewerAdded, Template: "review", Operation: string(op.ID), Brief: true},
		},
	}

	h.svc.apply(
		WithGitLab(h.src),
		WithNotify(store),
		WithWatches(func() (WatchConfig, error) { return h.cfg, h.err }),
		WithLocator(urlLocator{"gl/g/proj": "/src/proj"}),
	)
	h.inst, _ = h.svc.gitlab.get("work")

	return h
}

func (h *watchHarness) refresh(mrs ...gitlab.MR) {
	h.src.mu.Lock()
	h.src.mrs = mrs
	h.src.mu.Unlock()
	h.svc.refreshGitLab(context.Background(), h.inst)
}

func (h *watchHarness) triggered() []mission.Mission {
	var out []mission.Mission

	for _, ms := range h.svc.store.Snapshot().Missions {
		if ms.Trigger != "" {
			out = append(out, ms)
		}
	}

	return out
}

func watchMR(iid int, author string, lane gitlab.Lane, reviewers ...string) gitlab.MR {
	mr := gitlab.MR{
		Project: "g/proj", IID: iid, Title: "Widgets", Author: author, Lane: lane,
		SourceBranch: "feat", TargetBranch: "main", SSHURL: "git@gl:g/proj.git",
		WebURL: "https://gl/g/proj/-/merge_requests/1",
	}
	for _, r := range reviewers {
		mr.Reviewers = append(mr.Reviewers, gitlab.Reviewer{Username: r})
	}

	return mr
}

func TestWatchStartsAMissionOnALaneChange(t *testing.T) {
	h := newWatchHarness(t)

	// The first answer is only a baseline: an MR already waiting on me when q
	// starts is not news.
	h.refresh(watchMR(1, "me", gitlab.LaneRespond), watchMR(2, "me", gitlab.LaneWaiting))

	if got := h.triggered(); len(got) != 0 {
		t.Fatalf("baseline fired: %+v", got)
	}

	h.refresh(watchMR(1, "me", gitlab.LaneRespond), watchMR(2, "me", gitlab.LaneRespond))

	got := h.triggered()
	if len(got) != 1 {
		t.Fatalf("missions = %+v", got)
	}

	ms := got[0]
	if ms.Name != "!2 proj pqa" || ms.Prompt != "Address feedback on g/proj!2" || !ms.Queued ||
		ms.Tool != mission.ToolClaude || ms.Model != "opus" || ms.Effort != "high" ||
		ms.CheckoutBranches["proj"] != "feat" || len(ms.ExtraRepos) != 2 || ms.ExtraRepos[1].Path != "/src/web" || ms.Trigger != "watch:respond:work/g/proj!2" {
		t.Fatalf("mission = %+v", ms)
	}

	notes := h.svc.notify.List()
	if len(notes) != 1 || notes[0].Action.MissionID != string(ms.ID) || !strings.Contains(notes[0].Body, "waiting → respond") {
		t.Fatalf("notifications = %+v", notes)
	}

	// Bouncing back while that mission is still open does not start another.
	h.refresh(watchMR(2, "me", gitlab.LaneWaiting))
	h.refresh(watchMR(2, "me", gitlab.LaneRespond))

	if got := h.triggered(); len(got) != 1 {
		t.Fatalf("a second mission while the first is open: %d", len(got))
	}

	// Once it is closed, the next round of feedback gets a fresh one.
	if _, err := h.svc.SetStatus(ms.ID, mission.StatusClosed); err != nil {
		t.Fatal(err)
	}

	h.refresh(watchMR(2, "me", gitlab.LaneWaiting))
	h.refresh(watchMR(2, "me", gitlab.LaneRespond))

	if got := h.triggered(); len(got) != 2 {
		t.Fatalf("missions after the first closed = %d", len(got))
	}
}

func TestWatchReviewerAddedBriefsWithTheDefaultAgent(t *testing.T) {
	h := newWatchHarness(t)

	h.refresh()
	h.refresh(watchMR(7, "alice", gitlab.LanePQAWaiting, "me"))

	got := h.triggered()
	if len(got) != 1 {
		t.Fatalf("missions = %+v", got)
	}

	if ms := got[0]; ms.Queued || ms.Tool != mission.ToolCodex || ms.Model != "" || ms.Prompt != "Review g/proj!7" {
		t.Fatalf("mission = %+v", ms)
	}
}

func TestWatchFailureIsNotified(t *testing.T) {
	h := newWatchHarness(t)
	h.cfg.Watches[0].Template = "gone"

	h.refresh()

	h.refresh(watchMR(3, "me", gitlab.LaneRespond))

	notes := h.svc.notify.List()
	if len(notes) != 1 || !strings.Contains(notes[0].Body, `no template named "gone"`) ||
		notes[0].Action.Kind != notify.ActionWeb {
		t.Fatalf("notifications = %+v", notes)
	}

	if got := h.triggered(); len(got) != 0 {
		t.Fatalf("missions = %+v", got)
	}
}

func TestWatchSkipsInvalidWatchesAndUnreadableConfig(t *testing.T) {
	h := newWatchHarness(t)
	h.cfg.Watches[0].Lane = "nope"

	h.refresh()
	h.refresh(watchMR(1, "me", gitlab.LaneRespond), watchMR(2, "alice", gitlab.LanePQAWaiting, "me"))

	if got := h.triggered(); len(got) != 1 || got[0].Trigger != "watch:asked:work/g/proj!2" {
		t.Fatalf("missions = %+v", got)
	}

	h.err = errors.New("bad config")
	h.refresh(watchMR(3, "alice", gitlab.LanePQAWaiting, "me"))

	if got := h.triggered(); len(got) != 1 {
		t.Fatalf("fired with an unreadable config: %d", len(got))
	}
}

func TestWatchAgentLayers(t *testing.T) {
	cfg := WatchConfig{DefaultTool: mission.ToolAgy}
	tmpl := watch.Template{Tool: mission.ToolClaude, Model: "opus", Effort: "high"}

	for _, tc := range []struct {
		name  string
		w     watch.Watch
		tmpl  watch.Template
		tool  mission.Tool
		model string
		eff   string
	}{
		{"template", watch.Watch{}, tmpl, mission.ToolClaude, "opus", "high"},
		{"watch model", watch.Watch{Model: "sonnet"}, tmpl, mission.ToolClaude, "sonnet", "high"},
		{"other agent drops the template model", watch.Watch{Tool: mission.ToolCodex}, tmpl, mission.ToolCodex, "", ""},
		{"default", watch.Watch{}, watch.Template{}, mission.ToolAgy, "", ""},
	} {
		tool, model, eff := watchAgent(cfg, tc.w, tc.tmpl)
		if tool != tc.tool || model != tc.model || eff != tc.eff {
			t.Errorf("%s: got %s %q %q", tc.name, tool, model, eff)
		}
	}
}

func TestClip(t *testing.T) {
	if got := clip("héllo", 4); got != "h…" {
		t.Fatalf("clip = %q", got)
	}

	if got := clip("short", 10); got != "short" {
		t.Fatalf("clip = %q", got)
	}
}

// A restart compares the first answer with the cached one, so a change made
// while q was down still fires.
func TestWatchUsesTheCacheAsABaseline(t *testing.T) {
	h := newWatchHarness(t)
	h.refresh(watchMR(1, "me", gitlab.LaneWaiting))

	h.svc.gitlab.mu.Lock()
	h.inst.user, h.inst.mrs, h.inst.baseline = "", nil, false
	h.svc.gitlab.mu.Unlock()
	h.svc.loadGitLabCache()

	h.refresh(watchMR(1, "me", gitlab.LaneRespond))

	if got := h.triggered(); len(got) != 1 {
		t.Fatalf("missions after a restart = %d", len(got))
	}
}

// A different user sees a different board; comparing the two would make every
// MR look new.
func TestWatchIgnoresAChangeOfUser(t *testing.T) {
	h := newWatchHarness(t)
	h.refresh()

	h.svc.gitlab.mu.Lock()
	h.inst.user = "someone-else"
	h.svc.gitlab.mu.Unlock()

	h.refresh(watchMR(1, "me", gitlab.LaneRespond))

	if got := h.triggered(); len(got) != 0 {
		t.Fatalf("missions after a change of user = %d", len(got))
	}
}
