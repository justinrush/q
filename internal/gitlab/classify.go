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
//   - pqa:done: me has approved, whatever threads are still open, or me has
//     reviewed and the ball is with the author.
//   - pqa:waiting: me has not reviewed (or review was re-requested, which
//     GitLab reports as unreviewed again), or the author answered last in an
//     unresolved thread me took part in.
//
// On a GitLab too old to report review states, pqa:done falls back to "me
// approved, or me commented and has the last word in every open thread me is in".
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

	// The dev answering one of my threads puts it back on me whatever my
	// review state says: GitLab does not reset the state for a reply.
	for _, d := range mr.Discussions {
		if !d.Open() || !d.Has(me) {
			continue
		}

		if last := d.LastHuman(); last != me && (last == mr.Author || mr.AssignedTo(last)) {
			return LanePQAWaiting
		}
	}

	if mr.ReviewStateKnown {
		r, _ := mr.Reviewer(me)
		switch r.State {
		case ReviewUnreviewed, ReviewStarted, ReviewUnknown:
			return LanePQAWaiting
		default:
			return LanePQADone
		}
	}

	commented := false

	for _, d := range mr.Discussions {
		if d.Has(me) {
			commented = true

			if d.Open() && d.LastHuman() != me {
				return LanePQAWaiting
			}
		}
	}

	if commented {
		return LanePQADone
	}

	return LanePQAWaiting
}
