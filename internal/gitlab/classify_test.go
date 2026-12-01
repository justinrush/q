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

	tests := []struct {
		name   string
		mr     MR
		want   Lane
		listed bool
	}{
		{
			name: "authored draft", listed: true, want: LaneDraft,
			mr: MR{Author: me, Draft: true, Discussions: []Discussion{thread(false, "bob")}},
		},
		{
			name: "authored with no reviewer waits", listed: true, want: LaneWaiting,
			mr: MR{Author: me},
		},
		{
			name: "authored pending reviewer waits", listed: true, want: LaneWaiting,
			mr: MR{Author: me, ReviewStateKnown: true, Reviewers: []Reviewer{{Username: "bob", State: ReviewUnreviewed}}},
		},
		{
			name: "authored with unanswered thread responds", listed: true, want: LaneRespond,
			mr: MR{Author: me, Reviewers: []Reviewer{{Username: "bob"}}, Discussions: []Discussion{thread(false, "bob")}},
		},
		{
			name: "authored after I answered waits", listed: true, want: LaneWaiting,
			mr: MR{Author: me, Reviewers: []Reviewer{{Username: "bob"}}, Discussions: []Discussion{thread(false, "bob", me)}},
		},
		{
			name: "resolved threads are ignored", listed: true, want: LaneWaiting,
			mr: MR{Author: me, Discussions: []Discussion{thread(true, "bob")}},
		},
		{
			name: "non-resolvable comments are ignored", listed: true, want: LaneWaiting,
			mr: MR{Author: me, Discussions: []Discussion{{Notes: []Note{{Author: "bob"}}}}},
		},
		{
			name: "system notes do not count as the last word", listed: true, want: LaneWaiting,
			mr: MR{Author: me, Discussions: []Discussion{{Resolvable: true, Notes: []Note{{Author: me}, {Author: "bob", System: true}}}}},
		},
		{
			name: "changes requested without threads responds", listed: true, want: LaneRespond,
			mr: MR{Author: me, ReviewStateKnown: true, Reviewers: []Reviewer{{Username: "bob", State: ReviewRequestedChanges}}},
		},
		{
			name: "approved waits on merge", listed: true, want: LaneWaiting,
			mr: MR{Author: me, ReviewStateKnown: true, Reviewers: []Reviewer{{Username: "bob", State: ReviewApproved, Approved: true}}},
		},
		{
			name: "someone else's draft is hidden", listed: false,
			mr: MR{Author: "alice", Draft: true, Reviewers: []Reviewer{{Username: me}}},
		},
		{
			name: "not a reviewer is hidden", listed: false,
			mr: MR{Author: "alice", Reviewers: []Reviewer{{Username: "bob"}}},
		},
		{
			name: "unreviewed is pqa waiting", listed: true, want: LanePQAWaiting,
			mr: MR{Author: "alice", ReviewStateKnown: true, Reviewers: []Reviewer{{Username: me, State: ReviewUnreviewed}}},
		},
		{
			name: "re-requested review is pqa waiting", listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewUnreviewed}},
				Discussions: []Discussion{thread(true, me, "alice")},
			},
		},
		{
			name: "reviewed is pqa done", listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewRequestedChanges}},
				Discussions: []Discussion{thread(false, me)},
			},
		},
		{
			name: "author replied to my thread is pqa waiting", listed: true, want: LanePQAWaiting,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewRequestedChanges}},
				Discussions: []Discussion{thread(false, me, "alice")},
			},
		},
		{
			name: "approved is pqa done", listed: true, want: LanePQADone,
			mr: MR{Author: "alice", ReviewStateKnown: true, Reviewers: []Reviewer{{Username: me, State: ReviewApproved}}},
		},
		{
			name: "approved stays pqa done when the author replies", listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", ReviewStateKnown: true,
				Reviewers:   []Reviewer{{Username: me, State: ReviewApproved, Approved: true}},
				Discussions: []Discussion{thread(false, me, "alice")},
			},
		},
		{
			name: "fallback: approved with an open thread is pqa done", listed: true, want: LanePQADone,
			mr: MR{
				Author: "alice", Reviewers: []Reviewer{{Username: me}}, ApprovedBy: []string{me},
				Discussions: []Discussion{thread(false, me, "alice")},
			},
		},
		{
			name: "fallback: untouched is pqa waiting", listed: true, want: LanePQAWaiting,
			mr: MR{Author: "alice", Reviewers: []Reviewer{{Username: me}}},
		},
		{
			name: "fallback: commented with last word is pqa done", listed: true, want: LanePQADone,
			mr: MR{Author: "alice", Reviewers: []Reviewer{{Username: me}}, Discussions: []Discussion{thread(false, me)}},
		},
		{
			name: "fallback: approved is pqa done", listed: true, want: LanePQADone,
			mr: MR{Author: "alice", Reviewers: []Reviewer{{Username: me}}, ApprovedBy: []string{me}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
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
