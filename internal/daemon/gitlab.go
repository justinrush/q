// The MR board: merge requests the user wrote or reviews, polled from each
// configured GitLab instance.
//
// Polling lives in the daemon rather than the board for the same reasons the
// model catalog does: one poller however many boards are open, a cache that
// survives restarts so the tab is populated at once, and stats that accumulate
// across sessions so the interval can be tuned on evidence.

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/gitlab"
)

// gitlabCacheFile is where the last answer and the stats are kept.
const gitlabCacheFile = "gitlab.json"

// gitlabSamples is how many refresh durations the stats summarize.
const gitlabSamples = 50

// GitLabSource is one GitLab instance the daemon can poll and act on.
type GitLabSource interface {
	Instance() gitlab.Instance
	Fetch(ctx context.Context) (string, []gitlab.MR, error)
	Close(ctx context.Context, project string, iid int) error
	SetDraft(ctx context.Context, project string, iid int) error
}

// WithGitLab attaches the instances the MR board shows.
func WithGitLab(sources ...GitLabSource) Option {
	return func(s *Service) {
		if s.gitlab == nil {
			s.gitlab = newMRBoard()
		}

		for _, src := range sources {
			s.gitlab.add(src)
		}
	}
}

// mrBoard is every instance's last answer.
type mrBoard struct {
	mu        sync.Mutex
	order     []string
	instances map[string]*mrInstance
}

// mrInstance is one instance's state.
type mrInstance struct {
	src gitlab.Instance
	api GitLabSource
	// refreshMu serializes refreshes of this instance.
	refreshMu  sync.Mutex
	kick       chan struct{}
	user       string
	mrs        []gitlab.MR
	stats      api.GitLabStats
	durations  []time.Duration
	refreshing bool
	// baseline says mrs is a real earlier answer, from a refresh or the cache,
	// that watches can compare the next one with.
	baseline bool
}

func newMRBoard() *mrBoard {
	return &mrBoard{instances: map[string]*mrInstance{}}
}

func (b *mrBoard) add(src GitLabSource) {
	inst := src.Instance()

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.instances[inst.Name]; !ok {
		b.order = append(b.order, inst.Name)
	}

	b.instances[inst.Name] = &mrInstance{src: inst, api: src, kick: make(chan struct{}, 1)}
}

func (b *mrBoard) get(name string) (*mrInstance, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	inst, ok := b.instances[name]

	return inst, ok
}

func (b *mrBoard) all() []*mrInstance {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := make([]*mrInstance, 0, len(b.order))
	for _, name := range b.order {
		out = append(out, b.instances[name])
	}

	return out
}

// state renders the board for clients. MRs are ordered by lane, then by most
// recently updated.
func (b *mrBoard) state() api.GitLabState {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := api.GitLabState{Instances: []api.GitLabInstanceStatus{}, MRs: []gitlab.MR{}}

	for _, name := range b.order {
		inst := b.instances[name]
		out.Instances = append(out.Instances, api.GitLabInstanceStatus{
			Name:       name,
			URL:        inst.src.URL,
			Refresh:    inst.src.Interval(),
			User:       inst.user,
			Refreshing: inst.refreshing,
			Stats:      inst.stats,
		})
		out.MRs = append(out.MRs, inst.mrs...)
	}

	sort.SliceStable(out.MRs, func(i, j int) bool {
		return out.MRs[i].UpdatedAt.After(out.MRs[j].UpdatedAt)
	})

	return out
}

// record folds one refresh into the instance's state and stats.
func (b *mrBoard) record(inst *mrInstance, start time.Time, took time.Duration, user string, mrs []gitlab.MR, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	st := &inst.stats
	st.Runs++
	st.LastStart = start
	st.LastDuration = took

	inst.durations = append(inst.durations, took)
	if len(inst.durations) > gitlabSamples {
		inst.durations = inst.durations[len(inst.durations)-gitlabSamples:]
	}

	summarize(st, inst.durations)

	if err != nil {
		st.Failures++
		st.LastError = err.Error()

		return
	}

	st.LastError = ""
	st.LastSuccess = start.Add(took)
	inst.user = user
	inst.mrs = mrs
}

// summarize fills the distribution fields of st from the recent durations.
func summarize(st *api.GitLabStats, durations []time.Duration) {
	st.Samples = len(durations)
	if len(durations) == 0 {
		return
	}

	sorted := slices.Clone(durations)
	slices.Sort(sorted)

	var total time.Duration
	for _, d := range sorted {
		total += d
	}

	st.Avg = total / time.Duration(len(sorted))
	st.P50 = percentile(sorted, 50)
	st.P95 = percentile(sorted, 95)
	st.Max = sorted[len(sorted)-1]
}

// percentile uses the nearest-rank method over sorted durations.
func percentile(sorted []time.Duration, p int) time.Duration {
	rank := (p*len(sorted) + 99) / 100
	rank = max(min(rank, len(sorted)), 1)

	return sorted[rank-1]
}

// GitLabState returns the MR board.
func (s *Service) GitLabState() api.GitLabState {
	if s.gitlab == nil {
		return api.GitLabState{Instances: []api.GitLabInstanceStatus{}, MRs: []gitlab.MR{}}
	}

	return s.gitlab.state()
}

// RunGitLabPollers refreshes every instance on its own interval until ctx is
// canceled. It returns at once when no instance is configured.
func (s *Service) RunGitLabPollers(ctx context.Context) {
	if s.gitlab == nil {
		return
	}

	s.loadGitLabCache()
	s.publishGitLab()

	var wg sync.WaitGroup

	for _, inst := range s.gitlab.all() {
		wg.Add(1)

		go func() {
			defer wg.Done()
			s.pollGitLab(ctx, inst)
		}()
	}

	wg.Wait()
}

// pollGitLab refreshes one instance now, then on its interval or when kicked.
func (s *Service) pollGitLab(ctx context.Context, inst *mrInstance) {
	ticker := time.NewTicker(inst.src.Interval())
	defer ticker.Stop()

	for {
		s.refreshGitLab(ctx, inst)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-inst.kick:
			ticker.Reset(inst.src.Interval())
		}
	}
}

// KickGitLab asks for an immediate refresh of one instance, or all when name
// is empty.
func (s *Service) KickGitLab(name string) error {
	if s.gitlab == nil {
		return fmt.Errorf("%w: no GitLab instance is configured", ErrInvalid)
	}

	if name != "" {
		inst, ok := s.gitlab.get(name)
		if !ok {
			return fmt.Errorf("%w: GitLab instance %q", ErrNotFound, name)
		}

		kickOnce(inst.kick)

		return nil
	}

	for _, inst := range s.gitlab.all() {
		kickOnce(inst.kick)
	}

	return nil
}

func kickOnce(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// refreshGitLab polls one instance, records the outcome, persists and announces it.
func (s *Service) refreshGitLab(ctx context.Context, inst *mrInstance) {
	inst.refreshMu.Lock()
	defer inst.refreshMu.Unlock()

	s.gitlab.mu.Lock()
	inst.refreshing = true
	s.gitlab.mu.Unlock()
	s.publishGitLab()

	start := s.now()
	user, mrs, err := inst.api.Fetch(ctx)
	took := s.now().Sub(start)

	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return
	}

	if err == nil {
		for i := range mrs {
			mrs[i].Instance = inst.src.Name
			mrs[i].LocalPath = s.localCheckout(ctx, mrs[i])
		}
	}

	s.gitlab.mu.Lock()
	inst.refreshing = false
	prevUser, prev, baseline := inst.user, inst.mrs, inst.baseline
	if err == nil {
		inst.baseline = true
	}
	s.gitlab.mu.Unlock()
	s.gitlab.record(inst, start, took, user, mrs, err)

	if err != nil {
		s.warn("refreshing GitLab MRs", "instance", inst.src.Name, "took", took, "error", err)
	} else if s.logger != nil {
		s.logger.Debug("refreshed GitLab MRs", "instance", inst.src.Name, "took", took, "mrs", len(mrs))
	}

	s.saveGitLabCache()
	s.publishGitLab()

	// A change of user would make every MR look new, as would a first answer
	// with nothing cached to compare it with.
	if err == nil && baseline && prevUser == user {
		s.runWatches(user, prev, mrs)
	}
}

// localCheckout finds a local clone of the MR's project.
func (s *Service) localCheckout(ctx context.Context, mr gitlab.MR) string {
	if s.locator == nil {
		return ""
	}

	for _, remote := range []string{mr.SSHURL, mr.HTTPURL} {
		if remote == "" {
			continue
		}

		if path, ok := s.locator.Locate(ctx, git.NormalizeURL(remote)); ok {
			return path
		}
	}

	return ""
}

// publishGitLab sends the whole board to every subscriber.
func (s *Service) publishGitLab() {
	if s.hub != nil {
		s.hub.Broadcast(api.EventGitLab, s.GitLabState())
	}
}

// CloseMR closes an MR, then refreshes its instance so it leaves the board.
func (s *Service) CloseMR(ctx context.Context, req api.GitLabMRRequest) (api.GitLabState, error) {
	return s.actOnMR(ctx, req, GitLabSource.Close)
}

// DraftMR marks an MR as a draft, then refreshes its instance.
func (s *Service) DraftMR(ctx context.Context, req api.GitLabMRRequest) (api.GitLabState, error) {
	return s.actOnMR(ctx, req, GitLabSource.SetDraft)
}

func (s *Service) actOnMR(
	ctx context.Context,
	req api.GitLabMRRequest,
	act func(GitLabSource, context.Context, string, int) error,
) (api.GitLabState, error) {
	if s.gitlab == nil {
		return api.GitLabState{}, fmt.Errorf("%w: no GitLab instance is configured", ErrInvalid)
	}

	if req.Project == "" || req.IID <= 0 {
		return api.GitLabState{}, fmt.Errorf("%w: an MR needs a project and an iid", ErrInvalid)
	}

	inst, ok := s.gitlab.get(req.Instance)
	if !ok {
		return api.GitLabState{}, fmt.Errorf("%w: GitLab instance %q", ErrNotFound, req.Instance)
	}

	if err := act(inst.api, ctx, req.Project, req.IID); err != nil {
		return api.GitLabState{}, err
	}

	s.refreshGitLab(ctx, inst)

	return s.GitLabState(), nil
}

// gitlabCache is the on-disk form of the board.
type gitlabCache struct {
	Instances map[string]gitlabCacheEntry `json:"instances"`
}

type gitlabCacheEntry struct {
	URL       string          `json:"url"`
	User      string          `json:"user,omitempty"`
	MRs       []gitlab.MR     `json:"mrs,omitempty"`
	Stats     api.GitLabStats `json:"stats"`
	Durations []time.Duration `json:"durations,omitempty"`
}

func (s *Service) gitlabCachePath() string {
	return filepath.Join(s.dirs.State, gitlabCacheFile)
}

// loadGitLabCache restores the last answer for every instance whose URL has not
// changed. Like the model cache, every failure is silent beyond a log line.
func (s *Service) loadGitLabCache() {
	data, err := os.ReadFile(s.gitlabCachePath()) // #nosec G304 -- a path q owns.
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.warn("reading the GitLab cache", "error", err)
		}

		return
	}

	var cache gitlabCache
	if err := json.Unmarshal(data, &cache); err != nil {
		s.warn("parsing the GitLab cache", "error", err)

		return
	}

	s.gitlab.mu.Lock()
	defer s.gitlab.mu.Unlock()

	for name, entry := range cache.Instances {
		inst, ok := s.gitlab.instances[name]
		if !ok || entry.URL != inst.src.URL {
			continue
		}

		inst.user = entry.User
		inst.mrs = entry.MRs
		inst.stats = entry.Stats
		inst.durations = entry.Durations
		inst.baseline = entry.User != ""
	}
}

// saveGitLabCache writes the board for the next daemon to start with.
func (s *Service) saveGitLabCache() {
	cache := gitlabCache{Instances: map[string]gitlabCacheEntry{}}

	s.gitlab.mu.Lock()
	for name, inst := range s.gitlab.instances {
		cache.Instances[name] = gitlabCacheEntry{
			URL:       inst.src.URL,
			User:      inst.user,
			MRs:       inst.mrs,
			Stats:     inst.stats,
			Durations: inst.durations,
		}
	}
	s.gitlab.mu.Unlock()

	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		s.warn("encoding the GitLab cache", "error", err)

		return
	}

	if err := writeFileAtomic(s.gitlabCachePath(), append(data, '\n')); err != nil {
		s.warn("writing the GitLab cache", "error", err)
	}
}
