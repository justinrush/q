package watch

import (
	"strings"
	"testing"

	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
)

func mr(iid int, author string, lane gitlab.Lane, reviewers ...string) gitlab.MR {
	out := gitlab.MR{Instance: "work", Project: "g/proj", IID: iid, Author: author, Lane: lane}
	for _, r := range reviewers {
		out.Reviewers = append(out.Reviewers, gitlab.Reviewer{Username: r})
	}

	return out
}

func names(fired []Fired) []string {
	var out []string
	for _, f := range fired {
		out = append(out, f.Watch.Name+":"+f.MR.Ref()+":"+f.From)
	}

	return out
}

func TestDetectLaneTransitions(t *testing.T) {
	respond := Watch{Name: "pqa", Event: EventLane, Lane: gitlab.LaneRespond, Template: "t", Operation: "o"}
	fromWaiting := respond
	fromWaiting.Name, fromWaiting.From = "fromWaiting", []string{string(gitlab.LaneWaiting)}
	off := respond
	off.Name, off.Disabled = "off", true

	before := []gitlab.MR{
		mr(1, "me", gitlab.LaneWaiting),
		mr(2, "me", gitlab.LaneRespond),
		mr(3, "me", gitlab.LaneDraft),
	}
	after := []gitlab.MR{
		mr(1, "me", gitlab.LaneRespond), // waiting → respond: both fire
		mr(2, "me", gitlab.LaneRespond), // stayed: nothing
		mr(3, "me", gitlab.LaneRespond), // draft → respond: only the unrestricted one
		mr(4, "me", gitlab.LaneRespond), // new on the board
	}

	got := strings.Join(names(Detect([]Watch{respond, fromWaiting, off}, "me", before, after)), " ")
	want := "pqa:g/proj!1:waiting fromWaiting:g/proj!1:waiting pqa:g/proj!3:draft pqa:g/proj!4:none"

	if got != want {
		t.Fatalf("fired\n %s\nwant\n %s", got, want)
	}
}

func TestDetectReviewerAdded(t *testing.T) {
	w := Watch{Name: "review", Event: EventReviewerAdded, Template: "t", Operation: "o"}

	before := []gitlab.MR{
		mr(1, "alice", gitlab.LanePQAWaiting, "me"),
		mr(2, "me", gitlab.LaneWaiting, "bob"),
	}
	after := []gitlab.MR{
		mr(1, "alice", gitlab.LanePQAWaiting, "me"),          // already a reviewer
		mr(2, "me", gitlab.LaneWaiting, "bob", "me"),         // my own MR
		mr(3, "carol", gitlab.LanePQAWaiting, "me"),          // newly asked
		mr(4, "dave", gitlab.LanePQAWaiting, "someone-else"), // not me
	}

	got := names(Detect([]Watch{w}, "me", before, after))
	if len(got) != 1 || got[0] != "review:g/proj!3:none" {
		t.Fatalf("fired %v", got)
	}

	// No user means nothing can be said about who was added.
	if got := Detect([]Watch{w}, "", before, after); len(got) != 0 {
		t.Fatalf("fired without a user: %v", names(got))
	}
}

func TestDetectScope(t *testing.T) {
	w := Watch{Name: "w", Event: EventLane, Lane: gitlab.LaneRespond, Projects: []string{"g"}, Instance: "work"}

	in := mr(1, "me", gitlab.LaneRespond)
	sub := mr(2, "me", gitlab.LaneRespond)
	sub.Project = "g/sub/proj"
	prefix := mr(3, "me", gitlab.LaneRespond)
	prefix.Project = "gx/proj"
	other := mr(4, "me", gitlab.LaneRespond)
	other.Instance = "home"

	got := names(Detect([]Watch{w}, "me", nil, []gitlab.MR{in, sub, prefix, other}))
	if strings.Join(got, " ") != "w:g/proj!1:none w:g/sub/proj!2:none" {
		t.Fatalf("fired %v", got)
	}
}

func TestValidate(t *testing.T) {
	ok := []Watch{
		{Name: "a", Event: EventLane, Lane: gitlab.LaneRespond, From: []string{OffBoard, "waiting"}, Template: "t", Operation: "o"},
		{Name: "b", Event: EventReviewerAdded, Template: "t", Operation: "o", Tool: mission.ToolCodex},
	}
	for _, w := range ok {
		if err := w.Validate(); err != nil {
			t.Fatalf("%s: %v", w.Name, err)
		}
	}

	bad := map[string]Watch{
		"needs a name":       {Event: EventReviewerAdded, Template: "t", Operation: "o"},
		`event "x"`:          {Name: "a", Event: "x", Template: "t", Operation: "o"},
		`lane "nope"`:        {Name: "a", Event: EventLane, Lane: "nope", Template: "t", Operation: "o"},
		`from lane "later"`:  {Name: "a", Event: EventLane, Lane: gitlab.LaneRespond, From: []string{"later"}, Template: "t", Operation: "o"},
		"takes no lane":      {Name: "a", Event: EventReviewerAdded, Lane: gitlab.LaneRespond, Template: "t", Operation: "o"},
		"needs a template":   {Name: "a", Event: EventReviewerAdded, Operation: "o"},
		"needs an operation": {Name: "a", Event: EventReviewerAdded, Template: "t"},
		`unknown tool "gpt"`: {Name: "a", Event: EventReviewerAdded, Template: "t", Operation: "o", Tool: "gpt"},
	}
	for want, w := range bad {
		if err := w.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
}

func TestFindTemplateIgnoresCase(t *testing.T) {
	all := []Template{{Name: "PQA feedback", Prompt: "p"}}
	if got, ok := FindTemplate(all, "pqa FEEDBACK"); !ok || got.Prompt != "p" {
		t.Fatalf("got %+v %v", got, ok)
	}

	if _, ok := FindTemplate(all, "review"); ok {
		t.Fatal("found a template that is not there")
	}
}

func TestAddRepos(t *testing.T) {
	op := mission.Operation{Repos: []mission.Repo{{Name: "api", Path: "/src/api"}}}
	ms := mission.Mission{ExtraRepos: []mission.Repo{{Name: "proj", Path: "/src/proj"}}}

	clashes := AddRepos(op, &ms, []string{"/src/api/", "/src/proj", "/other/api", "/src/web", ""})

	if len(clashes) != 1 || clashes[0] != "api" {
		t.Fatalf("clashes = %v", clashes)
	}

	if len(ms.ExtraRepos) != 2 || ms.ExtraRepos[1] != (mission.Repo{Name: "web", Path: "/src/web"}) {
		t.Fatalf("extra repos = %+v", ms.ExtraRepos)
	}
}
