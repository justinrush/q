// Watches: missions started on their own when the MR board changes.
//
// Each successful GitLab refresh is compared with the one before it, and every
// configured watch that matches a change starts a mission from its template.
// The config is read afresh at every refresh, so a watch or template edited on
// the board or by hand takes effect without restarting the daemon.

package daemon

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/notify"
	"github.com/justinrush/q/internal/watch"
)

// WatchConfig is what the watches need from the configuration.
type WatchConfig struct {
	Watches   []watch.Watch
	Templates []watch.Template
	// DefaultTool is the agent a mission gets when neither the watch nor its
	// template names one.
	DefaultTool mission.Tool
}

// WithWatches gives the service a way to read the watches. It is called on
// every refresh that could fire one, never cached.
func WithWatches(load func() (WatchConfig, error)) Option {
	return func(s *Service) { s.loadWatches = load }
}

// runWatches starts the missions the change from before to after calls for.
// before must be a real baseline for the same user; see watch.Detect.
func (s *Service) runWatches(me string, before, after []gitlab.MR) {
	if s.loadWatches == nil {
		return
	}

	cfg, err := s.loadWatches()
	if err != nil {
		s.warn("reading watches", "error", err)

		return
	}

	valid := make([]watch.Watch, 0, len(cfg.Watches))

	for _, w := range cfg.Watches {
		if err := w.Validate(); err != nil {
			s.warn("skipping an invalid watch", "error", err)

			continue
		}

		valid = append(valid, w)
	}

	for _, f := range watch.Detect(valid, me, before, after) {
		s.fireWatch(cfg, f)
	}
}

// fireWatch starts one watch's mission and says so with a notification, or
// says why it could not.
func (s *Service) fireWatch(cfg WatchConfig, f watch.Fired) {
	trigger := f.Watch.Trigger(f.MR)

	if open, ok := s.openTriggered(trigger); ok {
		if s.logger != nil {
			s.logger.Info("watch already has an open mission on this MR",
				"watch", f.Watch.Name, "mr", f.MR.Ref(), "mission", open.Name)
		}

		return
	}

	ms, note, err := s.watchMission(cfg, f, trigger)
	if err != nil {
		s.warn("watch could not start a mission", "watch", f.Watch.Name, "mr", f.MR.Ref(), "error", err)
		s.notifyWatch(notify.Input{
			Title:  fmt.Sprintf("Watch %s could not start a mission on %s", f.Watch.Name, f.MR.Ref()),
			Body:   err.Error(),
			Action: notify.Action{Kind: notify.ActionWeb, URL: f.MR.WebURL},
		})

		return
	}

	if s.logger != nil {
		s.logger.Info("watch started a mission", "watch", f.Watch.Name, "mr", f.MR.Ref(), "mission", ms.Name, "queued", ms.Queued)
	}

	body := watchReason(f) + "\n" + f.MR.Title
	if note != "" {
		body += "\n" + note
	}

	s.notifyWatch(notify.Input{
		Title:  fmt.Sprintf("Watch %s started %s", f.Watch.Name, ms.Name),
		Body:   body,
		Action: notify.Action{Kind: notify.ActionMission, MissionID: string(ms.ID)},
		Source: string(ms.ID),
	})
}

// openTriggered finds a mission the same watch started on the same MR that is
// not yet closed.
func (s *Service) openTriggered(trigger string) (mission.Mission, bool) {
	for _, ms := range s.store.Snapshot().Missions {
		if ms.Trigger == trigger && !ms.Status.Terminal() {
			return ms, true
		}
	}

	return mission.Mission{}, false
}

// watchMission creates the mission a fired watch asks for.
func (s *Service) watchMission(cfg WatchConfig, f watch.Fired, trigger string) (mission.Mission, string, error) {
	w := f.Watch

	tmpl, ok := watch.FindTemplate(cfg.Templates, w.Template)
	if !ok {
		return mission.Mission{}, "", fmt.Errorf("no template named %q", w.Template)
	}

	op, err := s.watchOperation(w.Operation)
	if err != nil {
		return mission.Mission{}, "", err
	}

	draft, note, err := watch.MissionForMR(f.MR, op, watch.Expand(tmpl.Prompt, f.MR))
	if err != nil {
		return mission.Mission{}, "", err
	}

	if clashes := watch.AddRepos(op, &draft, tmpl.Repos); len(clashes) > 0 {
		skipped := "skipped template repos " + strings.Join(clashes, ", ") + ": another repo already has that name"
		note = strings.TrimSpace(note + "\n" + skipped)
	}

	tool, model, effort := watchAgent(cfg, w, tmpl)

	ms, err := s.CreateMission(api.CreateMissionRequest{
		OperationID:      op.ID,
		Name:             draft.Name + " " + tmpl.Name,
		Prompt:           draft.Prompt,
		Tool:             tool,
		Model:            model,
		Effort:           effort,
		ExtraRepos:       draft.ExtraRepos,
		BaseBranches:     draft.BaseBranches,
		CheckoutBranches: draft.CheckoutBranches,
		Queued:           !w.Brief,
		Trigger:          trigger,
	})
	if err != nil {
		return mission.Mission{}, "", err
	}

	return ms, note, nil
}

// watchAgent picks the agent, model and effort: the watch's, over the
// template's, over the configured default agent with its own default model. A
// watch that names a different agent from its template does not inherit the
// template's model, which would belong to the other agent.
func watchAgent(cfg WatchConfig, w watch.Watch, tmpl watch.Template) (mission.Tool, string, string) {
	tool, model, effort := tmpl.Tool, tmpl.Model, tmpl.Effort

	if w.Tool != "" && w.Tool != tool {
		tool, model, effort = w.Tool, "", ""
	}

	if w.Model != "" {
		model = w.Model
	}

	if w.Effort != "" {
		effort = w.Effort
	}

	if tool == "" {
		tool = cfg.DefaultTool
	}

	return tool, model, effort
}

// watchOperation finds an operation by id, or by a name only one operation has.
func (s *Service) watchOperation(ref string) (mission.Operation, error) {
	ref = strings.TrimSpace(ref)
	snap := s.store.Snapshot()

	if op, ok := snap.Operation(mission.OperationID(ref)); ok {
		return op, nil
	}

	var found []mission.Operation

	for _, op := range snap.Operations {
		if strings.EqualFold(op.Name, ref) {
			found = append(found, op)
		}
	}

	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return mission.Operation{}, fmt.Errorf("no operation %q", ref)
	default:
		return mission.Operation{}, fmt.Errorf("%d operations are named %q; use the id", len(found), ref)
	}
}

// watchReason says what happened to the MR, for the notification.
func watchReason(f watch.Fired) string {
	if f.Watch.Event == watch.EventReviewerAdded {
		return f.MR.Ref() + " asked you to review"
	}

	return fmt.Sprintf("%s moved %s → %s", f.MR.Ref(), f.From, f.MR.Lane)
}

// notifyWatch raises a notification when the service has a store for them.
func (s *Service) notifyWatch(in notify.Input) {
	if s.notify == nil {
		return
	}

	in.Title = clip(in.Title, notify.MaxTitle)
	in.Body = clip(in.Body, notify.MaxBody)

	if _, err := s.CreateNotification(in); err != nil {
		s.warn("raising a watch notification", "error", err)
	}
}

// clip shortens s to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}

	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	return s[:cut] + "…"
}
