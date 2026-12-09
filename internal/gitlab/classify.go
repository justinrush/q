package gitlab

// Classify places an open MR in a lane from the point of view of user me. The
// second result is false when the MR does not belong on the board at all: a
// draft someone else is still writing, or one me neither develops nor reviews.
//
// me is the dev on an MR they authored, and on one they are assigned to but do
// not review: MRs a bot opens on someone's behalf name that person as assignee.
//
// MRs me develops:
//   - draft: the MR is a draft.
//   - respond: someone else has the last word in an unresolved thread, or a
//     reviewer requested changes and review has not been re-requested, or
//     GitLab reports the MR is fully approved and mergeable.
//   - waiting: anything else, including a pending reviewer or no reviewer.
//
// MRs me reviews:
//   - pqa:done: me has approved, or me is in unresolved threads and none of
//     them ends with a comment from the developer.
//   - pqa:waiting: me has not approved and either me is in no unresolved
//     thread or the developer commented last in one me is in. Threads me
//     never wrote in, such as a bot's review findings, are ignored.
func Classify(me string, mr MR) (Lane, bool) {
	if me == "" {
		return "", false
	}

	_, reviewer := mr.Reviewer(me)

	if mr.Author == me || (!reviewer && mr.AssignedTo(me)) {
		return classifyAuthored(me, mr), true
	}

	if !reviewer || mr.Draft {
		return "", false
	}

	return classifyReview(me, mr), true
}

func classifyAuthored(me string, mr MR) Lane {
	if mr.Draft {
		return LaneDraft
	}

	for _, d := range mr.Discussions {
		if d.Open() {
			if last := d.LastHuman(); last != "" && last != me {
				return LaneRespond
			}
		}
	}

	for _, r := range mr.Reviewers {
		if r.Username != me && r.State == ReviewRequestedChanges {
			return LaneRespond
		}
	}

	if mr.ReadyToMerge {
		return LaneRespond
	}

	return LaneWaiting
}

func classifyReview(me string, mr MR) Lane {
	// An approval is me signing off: open threads after it are the author's to
	// tidy up and do not need me again.
	if mr.ApprovedByUser(me) {
		return LanePQADone
	}

	// Only threads me took part in count: a bot's or another reviewer's open
	// threads say nothing about whether me has reviewed, and a developer's
	// reply in one of them is not addressed to me.
	hasOpenThread := false

	for _, d := range mr.Discussions {
		if !d.Open() || !d.Has(me) {
			continue
		}

		hasOpenThread = true
		last := d.LastHuman()
		if last != "" && last != me && (last == mr.Author || mr.AssignedTo(last)) {
			return LanePQAWaiting
		}
	}

	if hasOpenThread {
		return LanePQADone
	}

	return LanePQAWaiting
}
