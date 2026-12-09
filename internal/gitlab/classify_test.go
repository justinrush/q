package gitlab

import "testing"

func thread(resolved bool, authors ...string) Discussion {
	d := Discussion{Resolvable: true, Resolved: resolved}
	for _, a := range authors {
		d.Notes = append(d.Notes, Note{Author: a})
	}

	return d
}

func TestClassify(t *testing.T) {
	t.Parallel()

	const me = "me"

	tests := map[string]struct {
		mr     MR
		want   Lane
		listed bool
	}{
		"authored draft": {
			listed: true, want: LaneDraft,
			mr: MR{Author: me, Draft: true, Discussions: []Discussion{thread(false, "bob")}},
		},
		"authored with no reviewer waits": {
			listed: true, want: LaneWaiting,
			mr: MR{Author: me},
		},
		"authored pending reviewer waits": {
			listed: true, want: LaneWaiting,
			mr: MR{Author: me, ReviewStateKnown: true, Reviewers: []Reviewer{{Username: "bob", State: ReviewUnreviewed}}},
		},
		"authored with unanswered thread responds": {
			listed: true, want: LaneRespond,
			mr: MR{Author: me, Reviewers: []Reviewer{{Username: "bob"}}, Discussions: []Discussion{thread(false, "bob")}},
		},
		"authored after I answered waits": {
			listed: true, want: LaneWaiting,
			mr: MR{Author: me, Reviewers: []Reviewer{{Username: "bob"}}, Discussions: []Discussion{thread(false, "bob", me)}},
		},
		"resolved threads are ignored": {
			listed: true, want: LaneWaiting,
			mr: MR{Author: me, Discussions: []Discussion{thread(true, "bob")}},
		},
		"non-resolvable comments are ignored": {
			listed: true, want: LaneWaiting,
			mr: MR{Author: me, Discussions: []Discussion{{Notes: []Note{{Author: "bob"}}}}},
		},
		"system notes do not count as the last word": {
			listed: true, want: LaneWaiting,
			mr: MR{Author: me, Discussions: []Discussion{{Resolvable: true, Notes: []Note{{Author: me}, {Author: "bob", System: true}}}}},
		},
		"changes requested without threads responds": {
			listed: true, want: LaneRespond,
			mr: MR{Author: me, ReviewStateKnown: true, Reviewers: []Reviewer{{Username: "bob", State: ReviewRequestedChanges}}},
		},
		"individual reviewer approval does not make MR ready": {
			listed: true, want: LaneWaiting,
			mr: MR{Author: me, ReviewStateKnown: true, Reviewers: []Reviewer{{Username: "bob", State: ReviewApproved, Approved: true}}},
		},
		"authored and ready to merge needs me": {
			listed: true, want: LaneRespond,
			mr: MR{Author: me, ReadyToMerge: true},
		},
		"assigned bot MR is mine to develop": {
			listed: true, want: LaneRespond,
			mr: MR{Author: "bot", Assignees: []string{me}, Reviewers: []Reviewer{{Username: "bob"}}, Discussions: []Discussion{thread(false, "bob")}},
		},
		"assigned bot draft is my draft": {
			listed: true, want: LaneDraft,
			mr: MR{Author: "bot", Draft: true, Assignees: []string{me}},
		},
		"assigned and reviewing is a review": {
			listed: true, want: LanePQAWaiting,
			mr: MR{Author: "alice", Assignees: []string{me}, ReviewStateKnown: true, Reviewers: []Reviewer{{Username: me, State: ReviewUnreviewed}}},
		},
		"assignee replied to my thread on a bot MR is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "bot", Assignees: []string{"alice"}, ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewRequestedChanges}},
				Discussions: []Discussion{thread(false, me, "alice")},
			},
		},
		"someone else's draft is hidden": {
			listed: false,
			mr:     MR{Author: "alice", Draft: true, Reviewers: []Reviewer{{Username: me}}},
		},
		"not a reviewer is hidden": {
			listed: false,
			mr:     MR{Author: "alice", Reviewers: []Reviewer{{Username: "bob"}}},
		},
		"unreviewed is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{Author: "alice", ReviewStateKnown: true, Reviewers: []Reviewer{{Username: me, State: ReviewUnreviewed}}},
		},
		"reviewed with only resolved threads is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewReviewed}},
				Discussions: []Discussion{thread(true, me, "alice")},
			},
		},
		"unreviewed after I answered the author is pqa done": {
			listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewUnreviewed}},
				ApprovedBy:  []string{"bob"},
				Discussions: []Discussion{thread(false, me, "alice", me)},
			},
		},
		"review started with only non-developers commenting last is pqa done": {
			listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", Assignees: []string{me}, ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewStarted}},
				Discussions: []Discussion{thread(false, me), thread(false, "alice", "bob"), thread(true, "alice")},
			},
		},
		"reviewed is pqa done": {
			listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewRequestedChanges}},
				Discussions: []Discussion{thread(false, me)},
			},
		},
		"author replied to my thread is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewRequestedChanges}},
				Discussions: []Discussion{thread(false, me, "alice")},
			},
		},
		"author answering someone else's thread is pqa done": {
			listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewReviewed}},
				Discussions: []Discussion{thread(false, me), thread(false, "bob", "alice")},
			},
		},
		"only a bot's open threads is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "alice", Assignees: []string{"alice"}, ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewUnreviewed}},
				Discussions: []Discussion{thread(false, "d11-bot"), thread(false, "d11-bot")},
			},
		},
		"only another reviewer's open thread is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewUnreviewed}, {Username: "bob"}},
				Discussions: []Discussion{thread(false, "bob")},
			},
		},
		"author answering another reviewer before I review is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewUnreviewed}, {Username: "bob"}},
				Discussions: []Discussion{thread(false, "bob", "alice")},
			},
		},
		"approved is pqa done": {
			listed: true, want: LanePQADone,
			mr: MR{Author: "alice", ReviewStateKnown: true, Reviewers: []Reviewer{{Username: me, State: ReviewApproved}}},
		},
		"approved stays pqa done when the author replies": {
			listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewApproved, Approved: true}},
				Discussions: []Discussion{thread(false, me, "alice")},
			},
		},
		"approval list with an open thread is pqa done": {
			listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", Reviewers: []Reviewer{{Username: me}}, ApprovedBy: []string{me},
				Discussions: []Discussion{thread(false, me, "alice")},
			},
		},
		"unknown review state with no threads is pqa waiting": {
			listed: true, want: LanePQAWaiting,
			mr: MR{Author: "alice", Reviewers: []Reviewer{{Username: me}}},
		},
		"unknown review state with my thread is pqa done": {
			listed: true, want: LanePQADone,
			mr: MR{Author: "alice", Reviewers: []Reviewer{{Username: me}}, Discussions: []Discussion{thread(false, me)}},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, listed := Classify(me, tt.mr)
			if listed != tt.listed || got != tt.want {
				t.Fatalf("Classify = (%q, %v), want (%q, %v)", got, listed, tt.want, tt.listed)
			}
		})
	}
}

func TestInstanceURLs(t *testing.T) {
	t.Parallel()

	inst := Instance{URL: "gitlab.example.com/"}
	if got := inst.BaseURL(); got != "https://gitlab.example.com" {
		t.Fatalf("BaseURL = %q", got)
	}

	if got := inst.Host(); got != "gitlab.example.com" {
		t.Fatalf("Host = %q", got)
	}

	if got := (Instance{}).Interval(); got != DefaultRefresh {
		t.Fatalf("Interval = %v", got)
	}
}
