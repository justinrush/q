package mission

import "strings"

// branchPrefixes are the ways a user or an agent spells a branch on origin
// that are not the branch's own name. They are stripped longest first so that
// "refs/remotes/origin/main" does not stop at "remotes/origin/main".
var branchPrefixes = []string{"refs/remotes/origin/", "refs/heads/", "origin/"}

// OriginBranch reduces a branch as it was typed to the bare name on origin that
// provisioning fetches, so "origin/main", "refs/heads/main" and
// "refs/remotes/origin/main" all mean "main".
//
// q's own mission prompt describes worktrees as "from origin/main", and an agent
// queueing follow-up work copies that spelling into --base. Fetching it
// verbatim asks origin for refs/heads/origin/main, which does not exist.
//
// The cost is that a branch literally named "origin/..." cannot be chosen as a
// base, which no one does on purpose.
func OriginBranch(branch string) string {
	branch = strings.TrimSpace(branch)

	for _, prefix := range branchPrefixes {
		if name, ok := strings.CutPrefix(branch, prefix); ok {
			return strings.TrimSpace(name)
		}
	}

	return branch
}
