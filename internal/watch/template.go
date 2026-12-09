// Package watch turns changes on the MR board into missions.
//
// A watch is a rule in the config file: when an MR does something (enters a
// lane, or adds the user as a reviewer), start a mission on it from a named
// prompt template. The package decides what fired and what the mission should
// look like; the daemon owns when it runs and the store the mission lands in.
//
// It also holds what a template is and how one is filled in from an MR, because
// the board's own "n" action and a watch must agree on both.
package watch

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
)

// Template is a named starting prompt for a mission, with the repos it adds
// and the agent it should run on by default.
//
// Tool, Model and Effort are defaults, not requirements: empty means whatever
// q would pick without a template, and the mission form can still change them.
type Template struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
	// Repos are checkout paths a mission started from the template adds to
	// its operation's repos.
	Repos  []string     `json:"repos,omitempty"`
	Tool   mission.Tool `json:"tool,omitempty"`
	Model  string       `json:"model,omitempty"`
	Effort string       `json:"effort,omitempty"`
}

// Placeholders lists what a template's prompt may reference, in the order the
// Templates tab documents them.
var Placeholders = []struct{ Name, Desc string }{
	{"{ref}", "the MR's reference, e.g. group/repo!42"},
	{"{iid}", "the MR number, e.g. 42"},
	{"{title}", "the MR title"},
	{"{url}", "the MR's web URL"},
	{"{repo}", "the repository name, e.g. repo"},
	{"{project}", "the full project path, e.g. group/repo"},
	{"{source}", "the source branch"},
	{"{target}", "the target branch"},
	{"{author}", "the MR author's username"},
}

// Expand fills a template's placeholders from an MR. Unknown braces are left
// alone, so a prompt that mentions JSON or Go code survives intact.
func Expand(prompt string, mr gitlab.MR) string {
	return strings.NewReplacer(
		"{ref}", mr.Ref(),
		"{iid}", strconv.Itoa(mr.IID),
		"{title}", mr.Title,
		"{url}", mr.WebURL,
		"{repo}", path.Base(mr.Project),
		"{project}", mr.Project,
		"{source}", mr.SourceBranch,
		"{target}", mr.TargetBranch,
		"{author}", mr.Author,
	).Replace(prompt)
}

// FindTemplate looks a template up by name, ignoring case the way the editor
// does when it refuses a duplicate.
func FindTemplate(templates []Template, name string) (Template, bool) {
	for _, t := range templates {
		if strings.EqualFold(t.Name, name) {
			return t, true
		}
	}

	return Template{}, false
}

// MissionName names a mission on an MR by its number and repository. The MR's
// own title is left out: it often repeats the number already.
func MissionName(mr gitlab.MR) string {
	return fmt.Sprintf("!%d %s", mr.IID, path.Base(mr.Project))
}

// MissionForMR builds the mission for an MR within op.
//
// The MR's repository is added as an extra repo only when the operation does not
// already have it, matched by checkout path or by origin, and its worktree checks
// out the MR's source branch so pushing it updates the MR. An MR from a fork
// cannot be checked out from origin, so its mission branches from the target
// instead and note says so.
func MissionForMR(mr gitlab.MR, op mission.Operation, prompt string) (mission.Mission, string, error) {
	if mr.LocalPath == "" {
		return mission.Mission{}, "", fmt.Errorf("no local checkout of %s under the configured repo roots", mr.Project)
	}

	origins := map[string]bool{}
	for _, remote := range []string{mr.SSHURL, mr.HTTPURL} {
		if remote != "" {
			origins[git.NormalizeURL(remote)] = true
		}
	}

	ms := mission.Mission{
		OperationID: op.ID,
		Name:        MissionName(mr),
		Prompt:      prompt,
	}

	name := ""

	for _, repo := range op.Repos {
		if filepath.Clean(repo.Path) == filepath.Clean(mr.LocalPath) || (repo.URL != "" && origins[repo.URL]) {
			name = repo.Name

			break
		}
	}

	if name == "" {
		name = filepath.Base(mr.LocalPath)

		for _, repo := range op.Repos {
			if repo.Name == name {
				return mission.Mission{}, "", fmt.Errorf(
					"operation %s already has a repo named %s at %s; add %s to it by hand", op.Name, name, repo.Path, mr.LocalPath)
			}
		}

		ms.ExtraRepos = []mission.Repo{{Name: name, Path: mr.LocalPath}}
	}

	if mr.Fork() {
		ms.BaseBranches = map[string]string{name: mr.TargetBranch}

		return ms, mr.Ref() + " is from a fork, so the mission branches from " + mr.TargetBranch, nil
	}

	ms.CheckoutBranches = map[string]string{name: mr.SourceBranch}

	return ms, "", nil
}

// AddRepos adds a template's repos to a mission's extra repos, skipping any the
// operation or mission already holds by path, and any whose name is taken by a
// different checkout, which the daemon would refuse. It reports the names it
// skipped for a clash.
func AddRepos(op mission.Operation, ms *mission.Mission, paths []string) []string {
	var clashes []string

	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}

		repo := mission.Repo{Name: filepath.Base(filepath.Clean(p)), Path: p}
		dup, clash := false, false

		for _, have := range append(slices.Clone(op.Repos), ms.ExtraRepos...) {
			switch {
			case filepath.Clean(have.Path) == filepath.Clean(repo.Path):
				dup = true
			case have.Name == repo.Name:
				clash = true
			}
		}

		switch {
		case dup:
		case clash:
			clashes = append(clashes, repo.Name)
		default:
			ms.ExtraRepos = append(ms.ExtraRepos, repo)
		}
	}

	return clashes
}
