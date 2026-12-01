package git

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/paths"
	"github.com/justinrush/q/internal/runner"
)

const provisionGitBin = "/usr/bin/git"

// noSessions stands in for tmux. Provisioning never starts a session; it only
// asks whether one is still holding a worktree it is about to remove.
type noSessions struct{}

func (noSessions) HasSession(context.Context, string) bool { return false }
func (noSessions) KillSession(context.Context, string) error {
	return nil
}

// newTestProvisioner returns a provisioner whose git commands are faked.
func newTestProvisioner(t *testing.T) (*Provisioner, *runner.Fake, paths.Dirs) {
	t.Helper()

	root := t.TempDir()
	dirs := paths.Dirs{Data: filepath.Join(root, "data"), State: filepath.Join(root, "state")}

	if err := dirs.Ensure(); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	fake := runner.NewFake()

	return NewProvisioner(dirs, New(provisionGitBin, fake), noSessions{},
		WithBranchPrefix("jarush")), fake, dirs
}

// seedRepo registers the git answers provisioning one clean repo needs.
func seedRepo(fake *runner.Fake, repoPath, commonDir string) {
	fake.Expect(provisionGitBin+" -C "+repoPath+" rev-parse --git-common-dir", commonDir)
	fake.Expect(provisionGitBin+" -C "+repoPath+" symbolic-ref --short refs/remotes/origin/HEAD", "origin/main")
	fake.Expect(provisionGitBin+" -C "+commonDir+" rev-parse refs/remotes/origin/main", "deadbeefcafebabe")
	fake.ExpectExit(provisionGitBin+" -C "+commonDir+" show-ref --verify --quiet refs/heads/jarush/add-endpoint", 1, "")
}

func provisionOperation(repoPath string) mission.Operation {
	return mission.Operation{
		ID:    "op_aabbccddeeff",
		Name:  "Discussions API",
		Slug:  "discussions-api",
		Repos: []mission.Repo{{Name: "weave", Path: repoPath}},
	}
}

func provisionMission() mission.Mission {
	return mission.Mission{
		ID:     "ms_aabbccddeeff",
		Name:   "add endpoint",
		Slug:   "add-endpoint",
		Tool:   mission.ToolClaude,
		Status: mission.StatusBriefing,
	}
}

// If the daemon exits after git creates a worktree but before it journals that
// repo, the ownership marker makes the existing checkout safe to recover.
func TestPrepareRecoversUnjournaledOwnedWorktree(t *testing.T) {
	provisioner, fake, dirs := newTestProvisioner(t)
	ms := provisionMission()
	operation := provisionOperation("/dev/weave")

	state, err := provisioner.prepareMissionDir(operation, &ms)
	if err != nil {
		t.Fatalf("prepareMissionDir: %v", err)
	}

	if state.MissionID != ms.ID {
		t.Fatalf("provision owner = %q, want %q", state.MissionID, ms.ID)
	}

	worktreePath := filepath.Join(ms.MissionDir, "weave")
	if err := os.MkdirAll(worktreePath, 0o700); err != nil {
		t.Fatalf("creating interrupted worktree: %v", err)
	}

	seedRepo(fake, "/dev/weave", "/dev/weave/.git")
	fake.Expect(provisionGitBin+" -C /dev/weave/.git worktree list --porcelain", strings.Join([]string{
		"worktree " + worktreePath,
		"HEAD originalbase",
		"branch refs/heads/jarush/add-endpoint",
		"",
	}, "\n"))

	provisioned, err := provisioner.Prepare(t.Context(), operation, &ms)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	work := provisioned.Work["weave"]
	if work.BaseSHA != "originalbase" || work.Branch != "jarush/add-endpoint" || !work.Created {
		t.Errorf("recovered work = %+v", work)
	}

	for _, line := range fake.Argv() {
		if strings.Contains(line, "worktree add") {
			t.Errorf("recovery tried to recreate the worktree: %q", line)
		}
	}

	data, err := os.ReadFile(filepath.Join(dirs.MissionDir("discussions-api--add-endpoint"),
		mission.ArtifactDir, provisionStateFile))
	if err != nil {
		t.Fatalf("reading provision journal: %v", err)
	}

	if !strings.Contains(string(data), "originalbase") {
		t.Errorf("provision journal did not record recovered base:\n%s", data)
	}
}

// Two missions may have the same name in one operation. The ownership marker keeps
// the second from provisioning into the first mission's directory.
func TestPrepareUsesUniqueDirectoryForOwnershipConflict(t *testing.T) {
	provisioner, fake, dirs := newTestProvisioner(t)
	owner := provisionMission()
	owner.ID = "ms_111111111111"
	operation := provisionOperation("/dev/weave")

	if _, err := provisioner.prepareMissionDir(operation, &owner); err != nil {
		t.Fatalf("claiming first mission directory: %v", err)
	}

	seedRepo(fake, "/dev/weave", "/dev/weave/.git")

	ms := provisionMission()
	if _, err := provisioner.Prepare(t.Context(), operation, &ms); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	wantDir := dirs.MissionDir("discussions-api--add-endpoint--aabbccddeeff")
	if ms.MissionDir != wantDir {
		t.Errorf("MissionDir = %q, want %q", ms.MissionDir, wantDir)
	}
}

func TestDefaultBranchPrefixFallsBackToUser(t *testing.T) {
	t.Setenv("USER", "")
	t.Setenv("LOGNAME", "")

	if got := DefaultBranchPrefix(); got != "q" {
		t.Errorf("DefaultBranchPrefix() = %q, want q", got)
	}
}

// A mission may name the branch each of its repos is cut from. Everything else
// about the worktree — its path and its own branch — is unchanged, so the only
// observable difference is where the base SHA came from.
func TestProvisionBasesWorktreeOnTheMissionsBranch(t *testing.T) {
	cases := []struct {
		name    string
		bases   map[string]string
		wantRef string
	}{
		{
			name:    "no override uses the default branch",
			wantRef: "refs/remotes/origin/main",
		},
		{
			name:    "override bases on the named branch",
			bases:   map[string]string{"weave": "feat/x"},
			wantRef: "refs/remotes/origin/feat/x",
		},
		{
			name:    "an empty override falls back to the default branch",
			bases:   map[string]string{"weave": "  "},
			wantRef: "refs/remotes/origin/main",
		},
		{
			name:    "an override for another repo is ignored",
			bases:   map[string]string{"other": "feat/x"},
			wantRef: "refs/remotes/origin/main",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provisioner, fake, _ := newTestProvisioner(t)
			operation := provisionOperation("/dev/weave")

			ms := provisionMission()
			ms.BaseBranches = tc.bases

			seedRepo(fake, "/dev/weave", "/dev/weave/.git")
			fake.Expect(provisionGitBin+" -C /dev/weave/.git rev-parse "+tc.wantRef, "basesha1234567")

			provisioned, err := provisioner.Prepare(t.Context(), operation, &ms)
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}

			work := provisioned.Work["weave"]
			if work.BaseRef != tc.wantRef {
				t.Errorf("BaseRef = %q, want %q", work.BaseRef, tc.wantRef)
			}

			if work.Branch != "jarush/add-endpoint" {
				t.Errorf("Branch = %q, want the mission's own branch", work.Branch)
			}

			branch := strings.TrimPrefix(tc.wantRef, "refs/remotes/origin/")
			wantFetch := provisionGitBin + " -C /dev/weave/.git fetch --no-tags origin " +
				"+refs/heads/" + branch + ":refs/remotes/origin/" + branch

			if !strings.Contains(fake.Transcript(), wantFetch) {
				t.Errorf("did not fetch the base branch; wanted\n%s\ngot\n%s", wantFetch, fake.Transcript())
			}

			wantAdd := "worktree add -b jarush/add-endpoint " +
				filepath.Join(ms.MissionDir, "weave") + " " + work.BaseSHA

			if !strings.Contains(fake.Transcript(), wantAdd) {
				t.Errorf("did not cut the worktree from the base; wanted\n%s\ngot\n%s", wantAdd, fake.Transcript())
			}
		})
	}
}

// A base branch that origin does not have fails in the fetch. The message has to
// name the branch, or it is indistinguishable from the network being down.
func TestProvisionReportsAMissingBaseBranch(t *testing.T) {
	provisioner, fake, _ := newTestProvisioner(t)
	operation := provisionOperation("/dev/weave")

	ms := provisionMission()
	ms.BaseBranches = map[string]string{"weave": "gone"}

	seedRepo(fake, "/dev/weave", "/dev/weave/.git")
	fake.ExpectExit(provisionGitBin+" -C /dev/weave/.git fetch --no-tags origin "+
		"+refs/heads/gone:refs/remotes/origin/gone", 128,
		"fatal: couldn't find remote ref refs/heads/gone")

	_, err := provisioner.Prepare(t.Context(), operation, &ms)
	if err == nil {
		t.Fatal("Prepare succeeded on a base branch origin does not have")
	}

	for _, want := range []string{"gone", "weave"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// fetchGate holds every fetch until the expected number are in flight at once,
// so a provisioner that fetched one repo at a time would never get past it.
type fetchGate struct {
	runner.Runner

	want int

	mu       sync.Mutex
	waiting  int
	released chan struct{}
}

func newFetchGate(inner runner.Runner, want int) *fetchGate {
	return &fetchGate{Runner: inner, want: want, released: make(chan struct{})}
}

func (g *fetchGate) Run(ctx context.Context, s runner.Spec) (runner.Result, error) {
	if !slices.Contains(s.Args, "fetch") {
		return g.Runner.Run(ctx, s)
	}

	g.mu.Lock()
	g.waiting++

	if g.waiting == g.want {
		close(g.released)
	}
	g.mu.Unlock()

	select {
	case <-g.released:
		return g.Runner.Run(ctx, s)
	case <-time.After(5 * time.Second):
		return runner.Result{}, context.DeadlineExceeded
	}
}

func TestProvisionFetchesReposConcurrently(t *testing.T) {
	cases := []struct {
		name string
		// failing names the repos whose fetch fails.
		failing     []string
		wantErr     string
		wantCreated []string
	}{
		{
			name:        "every repo succeeds",
			wantCreated: []string{"alpha", "bravo", "charlie"},
		},
		{
			name:        "a failure leaves the others provisioned for rollback",
			failing:     []string{"bravo"},
			wantErr:     "provisioning bravo",
			wantCreated: []string{"alpha", "charlie"},
		},
		{
			name:        "the first failure in repo order is the one reported",
			failing:     []string{"charlie", "bravo"},
			wantErr:     "provisioning bravo",
			wantCreated: []string{"alpha"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, fake, dirs := newTestProvisioner(t)
			names := []string{"alpha", "bravo", "charlie"}
			operation := provisionOperation("")
			operation.Repos = nil

			for _, name := range names {
				path := "/dev/" + name
				operation.Repos = append(operation.Repos, mission.Repo{Name: name, Path: path})
				seedRepo(fake, path, path+"/.git")
			}

			for _, name := range tc.failing {
				fake.ExpectExit(provisionGitBin+" -C /dev/"+name+"/.git fetch --no-tags origin "+
					"+refs/heads/main:refs/remotes/origin/main", 128, "fatal: unable to access")
			}

			provisioner := NewProvisioner(dirs,
				New(provisionGitBin, newFetchGate(fake, len(names))), noSessions{},
				WithBranchPrefix("jarush"))

			ms := provisionMission()

			provisioned, err := provisioner.Prepare(t.Context(), operation, &ms)

			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("Prepare: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want one mentioning %q", err, tc.wantErr)
			}

			var created []string

			for name, work := range provisioned.Work {
				if work.Created {
					created = append(created, name)
				}
			}

			slices.Sort(created)

			if !slices.Equal(created, tc.wantCreated) {
				t.Errorf("created = %v, want %v", created, tc.wantCreated)
			}

			state, err := readProvisionState(filepath.Join(ms.MissionDir, mission.ArtifactDir, provisionStateFile))
			if err != nil {
				t.Fatalf("reading the journal: %v", err)
			}

			journaled := slices.Sorted(maps.Keys(state.Work))

			if !slices.Equal(journaled, tc.wantCreated) {
				t.Errorf("journaled = %v, want %v", journaled, tc.wantCreated)
			}
		})
	}
}

func TestChildReclaimPreservesParentWorktree(t *testing.T) {
	provisioner, _, dirs := newTestProvisioner(t)
	operation := provisionOperation("/dev/weave")
	parent := provisionMission()
	parent.ID = "ms_parent123456"
	parent.MissionDir = dirs.MissionDir("parent")
	parent.Work = map[string]mission.RepoWork{"weave": {RepoName: "weave", Created: true, WorktreePath: filepath.Join(parent.MissionDir, "weave"), Branch: "feature"}}
	if err := os.MkdirAll(parent.Work["weave"].WorktreePath, 0o700); err != nil {
		t.Fatal(err)
	}
	provisioner.parentLookup = func(id mission.MissionID) (mission.Mission, bool) { return parent, id == parent.ID }
	child := provisionMission()
	child.ID = "ms_child123456"
	child.ParentMissionID = parent.ID
	child.Slug = "child"
	prepared, err := provisioner.Prepare(t.Context(), operation, &child)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Work["weave"].WorktreePath != parent.Work["weave"].WorktreePath {
		t.Fatal("child did not borrow parent path")
	}
	child.Work = prepared.Work
	if _, err := provisioner.Reclaim(t.Context(), operation, child, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(parent.Work["weave"].WorktreePath); err != nil {
		t.Fatalf("parent worktree removed: %v", err)
	}
	if _, err := os.Stat(child.MissionDir); !os.IsNotExist(err) {
		t.Fatalf("child directory remains: %v", err)
	}
}

// A merge request's source branch is checked out as itself, not copied onto a
// new mission branch, so pushing the worktree updates the merge request.
func TestProvisionChecksOutAnExistingRemoteBranch(t *testing.T) {
	provisioner, fake, _ := newTestProvisioner(t)
	operation := provisionOperation("/dev/weave")

	ms := provisionMission()
	ms.CheckoutBranches = map[string]string{"weave": "feat/mr"}

	seedRepo(fake, "/dev/weave", "/dev/weave/.git")
	fake.Expect(provisionGitBin+" -C /dev/weave/.git rev-parse refs/remotes/origin/feat/mr", "mrsha1234567")
	fake.ExpectExit(provisionGitBin+" -C /dev/weave/.git show-ref --verify --quiet refs/heads/feat/mr", 1, "")

	provisioned, err := provisioner.Prepare(t.Context(), operation, &ms)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	work := provisioned.Work["weave"]
	if work.Branch != "feat/mr" || !work.Adopted || !work.Created || work.BaseSHA != "mrsha1234567" {
		t.Fatalf("work = %+v", work)
	}

	wantAdd := "worktree add --track -b feat/mr " + filepath.Join(ms.MissionDir, "weave") + " origin/feat/mr"
	if !strings.Contains(fake.Transcript(), wantAdd) {
		t.Fatalf("wanted\n%s\ngot\n%s", wantAdd, fake.Transcript())
	}
}

// A local copy that is merely behind is fast-forwarded before it is checked out.
func TestProvisionFastForwardsAStaleLocalBranch(t *testing.T) {
	provisioner, fake, _ := newTestProvisioner(t)
	operation := provisionOperation("/dev/weave")

	ms := provisionMission()
	ms.CheckoutBranches = map[string]string{"weave": "feat/mr"}

	seedRepo(fake, "/dev/weave", "/dev/weave/.git")
	fake.Expect(provisionGitBin+" -C /dev/weave/.git rev-parse refs/remotes/origin/feat/mr", "newsha")
	fake.Expect(provisionGitBin+" -C /dev/weave/.git show-ref --verify --quiet refs/heads/feat/mr", "")
	fake.Expect(provisionGitBin+" -C /dev/weave/.git rev-parse refs/heads/feat/mr", "oldsha")

	if _, err := provisioner.Prepare(t.Context(), operation, &ms); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	transcript := fake.Transcript()
	for _, want := range []string{
		"merge-base --is-ancestor oldsha newsha",
		"branch -f feat/mr newsha",
		"worktree add " + filepath.Join(ms.MissionDir, "weave") + " feat/mr",
	} {
		if !strings.Contains(transcript, want) {
			t.Errorf("missing %q in\n%s", want, transcript)
		}
	}
}

// Deleting a mission never deletes a branch it adopted, even a clean one that
// would otherwise be discarded.
func TestReclaimKeepsAdoptedBranch(t *testing.T) {
	provisioner, fake, dirs := newTestProvisioner(t)
	operation := provisionOperation("/dev/weave")

	ms := provisionMission()
	ms.MissionDir = dirs.MissionDir("adopted")
	worktree := filepath.Join(ms.MissionDir, "weave")
	ms.CheckoutBranches = map[string]string{"weave": "feat/mr"}
	ms.Work = map[string]mission.RepoWork{"weave": {
		RepoName: "weave", WorktreePath: worktree, Branch: "feat/mr", BaseSHA: "mrsha", Created: true, Adopted: true,
	}}

	if err := os.MkdirAll(worktree, 0o700); err != nil {
		t.Fatal(err)
	}

	seedRepo(fake, "/dev/weave", "/dev/weave/.git")
	fake.Expect(provisionGitBin+" -C "+worktree+" rev-list --count mrsha..HEAD", "0")

	report, err := provisioner.Reclaim(t.Context(), operation, ms, false)
	if err != nil {
		t.Fatalf("Reclaim: %v", err)
	}

	if !slices.Contains(report.KeptBranches, "feat/mr") || len(report.DeletedBranches) != 0 {
		t.Fatalf("report = %+v", report)
	}

	for _, line := range fake.Argv() {
		if strings.Contains(line, "branch -d") || strings.Contains(line, "branch -D") {
			t.Fatalf("deleted the adopted branch: %q", line)
		}
	}
}
