package tui

import (
	"context"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/terminal"
)

// fetchSnapshot loads the full state.
func (a *App) fetchSnapshot() tea.Cmd {
	return func() tea.Msg {
		snap, err := a.client.State(a.ctx())
		if err != nil {
			return toastMsg{text: "could not load state: " + err.Error(), err: true}
		}

		return snapshotMsg{Snapshot: snap}
	}
}

// fetchModels reads the model catalog from the daemon.
//
// A failure is silent rather than a toast: the catalog is advisory, the board
// works without it, and an agent q cannot reach is already reported by
// q doctor. Nagging about it every time a form opens would be noise.
func (a *App) fetchModels() tea.Cmd {
	return func() tea.Msg {
		models, err := a.client.Models(a.ctx())
		if err != nil {
			return modelsMsg{}
		}

		return modelsMsg{Models: models}
	}
}

// fetchBranches asks the daemon what branches a repo could be based on.
//
// A failure yields an empty list rather than a toast: the picker still accepts a
// typed branch name, and a dialog about git being unreachable would interrupt
// someone in the middle of writing a mission to tell them something the box in
// front of them already shows.
func (a *App) fetchBranches(repo mission.Repo, refresh bool) tea.Cmd {
	return func() tea.Msg {
		branches, err := a.client.Branches(a.ctx(), repo.Path, refresh)
		if err != nil {
			return branchesMsg{Repo: repo.Name}
		}

		return branchesMsg{Repo: repo.Name, Branches: branches}
	}
}

// startStream opens the event stream in a goroutine that forwards frames onto the
// model's channel.
//
// The goroutine owns the HTTP response body; the model only ever receives from the
// channel, which is what keeps bubbletea's single-operationed update loop intact.
//
// Each stream is numbered and the previous one is canceled, because the reader this
// replaces may be blocked on a half-open socket that will never error. Without
// both, a reconnect would leave a goroutine behind every time and the dead
// connection would still be able to report itself down.
func (a *App) startStream() tea.Cmd {
	if a.stopStream != nil {
		a.stopStream()
	}

	ctx, cancel := context.WithCancel(a.ctx())
	a.stopStream = cancel
	a.stream++
	stream := a.stream

	return func() tea.Msg {
		go func() {
			events := make(chan api.Event, 32)
			done := make(chan error, 1)

			go func() { done <- a.client.Stream(ctx, events) }()

			for {
				select {
				case event := <-events:
					a.events <- streamEventMsg{Stream: stream, Event: event}
				case err := <-done:
					a.events <- streamDownMsg{Stream: stream, Err: err}

					return
				}
			}
		}()

		return nil
	}
}

// listen waits for the next frame from the stream goroutine.
func (a *App) listen() tea.Cmd {
	return func() tea.Msg { return <-a.events }
}

// applyEvent folds one daemon event into the model.
//
// A snapshot frame replaces everything, which is what makes reconnecting safe: the
// daemon may have dropped this client while it was slow, and the first frame of a new
// connection brings it fully back in sync.
func (a *App) applyEvent(event api.Event) tea.Cmd {
	switch event.Name {
	case api.EventPing:
		return nil
	case api.EventSnapshot:
		var snap struct {
			Operations []mission.Operation `json:"operations"`
			Missions   []mission.Mission   `json:"missions"`
			Limits     []mission.Limit     `json:"limits"`
			Self       mission.HostInfo    `json:"self"`
			Peer       *mission.Peer       `json:"peer"`
		}

		if err := event.Decode(&snap); err != nil {
			return nil
		}

		a.snapshot.Operations = snap.Operations
		a.snapshot.Missions = snap.Missions
		a.snapshot.Limits = snap.Limits
		a.snapshot.Self = snap.Self
		a.snapshot.Peer = snap.Peer

		// Every connection opens with a snapshot, and the MR board is not part
		// of it, so a reconnect re-reads the board for anything it missed.
		// Notifications are not part of it either, and any raised while the
		// stream was down still have to pop up.
		return tea.Batch(a.applySnapshot(a.snapshot), a.fetchGitLab(), a.fetchNotifications())
	case api.EventNotification:
		return a.applyNotificationEvent(event)
	case api.EventGitLab:
		var state api.GitLabState
		if err := event.Decode(&state); err != nil {
			return nil
		}

		a.mrs.SetState(state)

		return nil
	case api.EventLimits:
		var limits api.Limits
		if err := event.Decode(&limits); err != nil {
			return nil
		}

		a.snapshot.Limits = limits.Limits
	case api.EventRemote:
		var status api.RemoteStatus
		if err := event.Decode(&status); err != nil {
			return nil
		}

		a.adoptRemote(status)
	case api.EventMission:
		var ms mission.Mission
		if err := event.Decode(&ms); err != nil {
			return nil
		}

		a.snapshot.PutMission(ms)
	case api.EventOperation:
		var operation mission.Operation
		if err := event.Decode(&operation); err != nil {
			return nil
		}

		a.snapshot.PutOperation(operation)
	case api.EventDeleted:
		var deleted api.Deleted
		if err := event.Decode(&deleted); err != nil {
			return nil
		}

		if deleted.Kind == api.KindMission {
			a.snapshot.DeleteMission(mission.MissionID(deleted.ID))
		} else {
			a.snapshot.DeleteOperation(mission.OperationID(deleted.ID))
		}
	default:
		return nil
	}

	return a.applySnapshot(a.snapshot)
}

// adoptRemote records the state of the pairing.
//
// The peer's identity is copied into the snapshot as well. It normally arrives
// with one, but a pairing made while the board is open is announced only by
// this event, and without the name every card the peer runs would be labeled
// with a bare host id until the next reconnect.
func (a *App) adoptRemote(status api.RemoteStatus) {
	a.remote = status
	a.snapshot.Self = status.Self

	switch {
	case status.Peer == nil:
		a.snapshot.Peer = nil
	case a.snapshot.Peer == nil:
		a.snapshot.Peer = &mission.Peer{HostInfo: *status.Peer}
	default:
		a.snapshot.Peer.HostInfo = *status.Peer
	}
}

// setStatus moves a mission to another lane.
func (a *App) setStatus(id mission.MissionID, to mission.Status, message string) tea.Cmd {
	return a.setStatusForce(id, to, message, false)
}

// setStatusForce moves a mission and permits an explicitly confirmed dirty finish.
func (a *App) setStatusForce(id mission.MissionID, to mission.Status, message string, force bool) tea.Cmd {
	return a.setStatusRequest(id, api.SetStatusRequest{To: to, Message: message, Force: force})
}

func (a *App) setStatusRequest(id mission.MissionID, req api.SetStatusRequest) tea.Cmd {
	return func() tea.Msg {
		ms, err := a.client.SetStatus(a.ctx(), id, req)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		if ms.Status == mission.StatusClosed {
			return toastMsg{text: "finished " + ms.Name + "; resources reclaimed"}
		}

		if ms.Finish.Token != "" {
			return toastMsg{text: ms.Name + ": finish requested · " + string(ms.Finish.Phase)}
		}
		return toastMsg{text: ms.Name + " → " + ms.Status.Label()}
	}
}

// openDebriefCmd opens a mission's debrief session.
func (a *App) openDebriefCmd(ms mission.Mission, mode string) tea.Cmd {
	attach := a.opts.AttachBin != "" && (mode == api.DebriefAttach || mode == api.DebriefSteal)
	steal := mode == api.DebriefSteal
	if attach {
		mode = api.DebriefPrepare
	}
	return func() tea.Msg {
		result, err := a.client.OpenDebrief(a.ctx(), ms.ID, mode)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return debriefOpenedMsg{Mission: ms, Result: result, Attach: attach, Steal: steal}
	}
}

// debriefOpenedMsg carries the outcome of opening a debrief.
type debriefOpenedMsg struct {
	Attach  bool
	Steal   bool
	Mission mission.Mission
	Result  api.Result
}

// messageAgentCmd sends text to a live agent, reviving the session if needed.
func (a *App) messageAgentCmd(id mission.MissionID, text string) tea.Cmd {
	return func() tea.Msg {
		ms, err := a.client.Message(a.ctx(), id, text)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: "sent to " + ms.Name}
	}
}

// createMission adds a mission, optionally launching it straight away.
func (a *App) createMission(msg submitMissionMsg) tea.Cmd {
	return func() tea.Msg {
		ms, err := a.client.CreateMission(a.ctx(), api.CreateMissionRequest{
			OperationID:      msg.OperationID,
			Name:             msg.Name,
			Prompt:           msg.Prompt,
			Tool:             msg.Tool,
			Model:            msg.Model,
			Effort:           msg.Effort,
			PlanMode:         msg.PlanMode,
			PlanTool:         msg.PlanTool,
			PlanModel:        msg.PlanModel,
			PlanEffort:       msg.PlanEffort,
			ExtraRepos:       msg.ExtraRepos,
			BaseBranches:     msg.BaseBranches,
			CheckoutBranches: msg.CheckoutBranches,
			Pin:              msg.Pin,
		})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		if !msg.Launch {
			return toastMsg{text: "created " + ms.Name}
		}

		launched, err := a.client.SetStatus(a.ctx(), ms.ID, api.SetStatusRequest{To: mission.StatusActive})
		if err != nil {
			return toastMsg{text: "created, but launching failed: " + err.Error(), err: true}
		}

		return toastMsg{text: launchedToast(a.snapshot, launched)}
	}
}

// createReview queues a mission that reviews another.
//
// It is queued, not launched outright, so that the scheduler places it: on
// the machine that holds the reviewed worktrees, and within the limit on how
// many agents run at once.
func (a *App) createReview(msg submitMissionMsg) tea.Cmd {
	return func() tea.Msg {
		ms, err := a.client.CreateMission(a.ctx(), api.CreateMissionRequest{
			ReviewOf: msg.ReviewOf,
			Name:     msg.Name,
			Prompt:   msg.Prompt,
			Tool:     msg.Tool,
			Model:    msg.Model,
			Effort:   msg.Effort,
			Queued:   true,
		})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: "queued " + ms.Name}
	}
}

// updateMission patches a mission.
func (a *App) updateMission(msg submitMissionMsg) tea.Cmd {
	return func() tea.Msg {
		req := api.UpdateMissionRequest{
			Name:        &msg.Name,
			Prompt:      &msg.Prompt,
			OperationID: &msg.OperationID,
		}

		// Tool, model, effort, and plan mode are immutable after launch, so they are
		// only sent for a mission that has not started.
		if ms, ok := a.snapshot.Mission(msg.ID); ok && !ms.Launched() {
			req.Tool = &msg.Tool
			req.Model = &msg.Model
			req.Effort = &msg.Effort
			req.PlanMode = &msg.PlanMode
			req.PlanTool = &msg.PlanTool
			req.PlanModel = &msg.PlanModel
			req.PlanEffort = &msg.PlanEffort
		}

		if ms, ok := a.snapshot.Mission(msg.ID); ok && ms.Status == mission.StatusBriefing {
			req.ExtraRepos = &msg.ExtraRepos
			req.BaseBranches = &msg.BaseBranches
		}

		if msg.HasPin {
			req.Pin = &msg.Pin
		}

		ms, err := a.client.UpdateMission(a.ctx(), msg.ID, req)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		if !msg.Launch {
			return toastMsg{text: "saved " + ms.Name}
		}

		if _, err := a.client.SetStatus(a.ctx(), ms.ID,
			api.SetStatusRequest{To: mission.StatusActive}); err != nil {
			return toastMsg{text: "saved, but launching failed: " + err.Error(), err: true}
		}

		return toastMsg{text: "launched " + ms.Name}
	}
}

// deleteMissionCmd removes a mission and reclaims what it provisioned.
//
// The outcome is reported rather than assumed: a branch kept because it holds commits is
// something the human needs to know about, since nothing else will mention it again.
func (a *App) deleteMissionCmd(ms mission.Mission, force bool) tea.Cmd {
	return func() tea.Msg {
		report, err := a.client.DeleteMission(a.ctx(), ms.ID, force)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: describeReport(ms, report), err: len(report.Failures) > 0}
	}
}

// fetchDeletePlan asks what deleting a mission would discard.
func (a *App) fetchDeletePlan(ms mission.Mission) tea.Cmd {
	return func() tea.Msg {
		plan, err := a.client.DeletePlan(a.ctx(), ms.ID)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return deletePlanMsg{Mission: ms, Plan: plan}
	}
}

// fetchFinishPlan asks what filing a mission would reclaim.
func (a *App) fetchFinishPlan(ms mission.Mission) tea.Cmd {
	return a.fetchFinishPlanWithMemory(ms, false)
}
func (a *App) fetchFinishPlanWithMemory(ms mission.Mission, skip bool) tea.Cmd {
	return func() tea.Msg {
		plan, err := a.client.DeletePlan(a.ctx(), ms.ID)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return finishPlanMsg{Mission: ms, Plan: plan, SkipMemory: skip}
	}
}

// deletePlanMsg carries what deleting a mission would discard.
type deletePlanMsg struct {
	Mission mission.Mission
	Plan    mission.Plan
}

// finishPlanMsg carries what moving a mission to closed would reclaim.
type finishPlanMsg struct {
	SkipMemory bool
	Mission    mission.Mission
	Plan       mission.Plan
}

// describeReport summarizes what a delete actually did.
func describeReport(ms mission.Mission, report mission.Report) string {
	if len(report.Failures) > 0 {
		return "deleted " + ms.Name + ", but: " + strings.Join(report.Failures, "; ")
	}

	if len(report.KeptBranches) > 0 {
		return "deleted " + ms.Name + ", kept branch " + strings.Join(report.KeptBranches, ", ")
	}

	return "deleted " + ms.Name
}

// approvePlan accepts a planning mission's plan, restarting its session to
// implement it.
func (a *App) approvePlan(ms mission.Mission) tea.Cmd {
	return func() tea.Msg {
		updated, err := a.client.SetStatus(a.ctx(), ms.ID,
			api.SetStatusRequest{To: mission.StatusActive, ApprovePlan: true})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: updated.Name + ": plan approved, implementing"}
	}
}

// setPlanMode flips an unlaunched mission's plan-mode flag.
func (a *App) setPlanMode(ms mission.Mission, planMode bool) tea.Cmd {
	return func() tea.Msg {
		updated, err := a.client.UpdateMission(a.ctx(), ms.ID, api.UpdateMissionRequest{PlanMode: &planMode})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		if updated.PlanMode {
			return toastMsg{text: updated.Name + ": plan mode on"}
		}

		return toastMsg{text: updated.Name + ": plan mode off"}
	}
}

// setQueued asks the daemon to start a mission on its own, or to stop doing so.
func (a *App) setQueued(ms mission.Mission, queued bool) tea.Cmd {
	return func() tea.Msg {
		updated, err := a.client.UpdateMission(a.ctx(), ms.ID, api.UpdateMissionRequest{Queued: &queued})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		if updated.Queued {
			return toastMsg{text: updated.Name + ": queued, starts when a slot is free"}
		}

		return toastMsg{text: updated.Name + ": no longer queued"}
	}
}

// takeMission asks the daemon to bring a mission to this machine.
func (a *App) takeMission(ms mission.Mission) tea.Cmd {
	return func() tea.Msg {
		taken, err := a.client.TakeMission(a.ctx(), ms.ID, api.TakeMissionRequest{})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: taken.Name + ": now runs here"}
	}
}

// takeMissionFresh asks the daemon to bring a mission here and start a new
// agent for it.
func (a *App) takeMissionFresh(ms mission.Mission) tea.Cmd {
	return func() tea.Msg {
		taken, err := a.client.TakeMission(a.ctx(), ms.ID, api.TakeMissionRequest{Fresh: true})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: taken.Name + ": started fresh here"}
	}
}

// sendMission asks the daemon to pin a mission to the paired machine and move
// it there.
func (a *App) sendMission(ms mission.Mission) tea.Cmd {
	return func() tea.Msg {
		sent, err := a.client.SendMission(a.ctx(), ms.ID)
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: sentToast(a.snapshot, sent)}
	}
}

// sentToast says where a sent mission is now.
func sentToast(snap mission.Snapshot, ms mission.Mission) string {
	there := snap.HostName(ms.Pin)

	switch {
	case !ms.Launched():
		return ms.Name + ": pinned to " + there + ", starts there"
	case ms.Lease.Holder == ms.Pin:
		return ms.Name + ": now runs on " + there
	}

	for _, badge := range ms.LocalBadges {
		if badge.Kind == mission.BadgeSending && badge.Detail != "" {
			return ms.Name + ": moves to " + there + " when it can (" + badge.Detail + ")"
		}
	}

	return ms.Name + ": moves to " + there + " when it can"
}

// launchedToast reports a launch, naming the other machine when it went there.
func launchedToast(snap mission.Snapshot, ms mission.Mission) string {
	if snap.Peer != nil && ms.Pin == snap.Peer.ID {
		if ms.Launched() {
			return "launched " + ms.Name + " on " + snap.HostName(ms.Pin)
		}

		return ms.Name + ": queued for " + snap.HostName(ms.Pin) + ", which cannot be reached now"
	}

	return "launched " + ms.Name
}

// reorderMission changes a mission's position within its lane.
func (a *App) reorderMission(ms mission.Mission, order int) tea.Cmd {
	return func() tea.Msg {
		if _, err := a.client.UpdateMission(a.ctx(), ms.ID, api.UpdateMissionRequest{Order: &order}); err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return refreshMsg{}
	}
}

// createOperation adds an operation.
func (a *App) createOperation(msg submitOperationMsg) tea.Cmd {
	return func() tea.Msg {
		operation, err := a.client.CreateOperation(a.ctx(), msg.toCreateOperationRequest())
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: "created " + operation.Name}
	}
}

// updateOperation patches an operation.
func (a *App) updateOperation(msg submitOperationMsg) tea.Cmd {
	return func() tea.Msg {
		operation, err := a.client.UpdateOperation(a.ctx(), msg.ID, msg.toUpdateOperationRequest())
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: "saved " + operation.Name}
	}
}

// deleteOperationCmd removes an operation and its missions.
func (a *App) deleteOperationCmd(operation mission.Operation, force bool) tea.Cmd {
	return func() tea.Msg {
		if err := a.client.DeleteOperation(a.ctx(), operation.ID, force); err != nil {
			return toastMsg{text: err.Error(), err: true}
		}

		return toastMsg{text: "deleted " + operation.Name}
	}
}

// attachSessionCmd releases Bubble Tea's terminal while tmux owns it. Inside
// tmux, switch-client changes the calling client's session; outside, it blocks until
// detach, at which point Bubble Tea restores the board.
func (a *App) attachSessionCmd(session string, steal bool) tea.Cmd {
	cmd := terminal.CurrentCommand(a.ctx(), a.opts.AttachBin, session, steal)
	return tea.Exec(cmd, func(err error) tea.Msg {
		if err != nil {
			return toastMsg{text: "attaching to mission: " + err.Error(), err: true}
		}
		return toastMsg{text: "returned from " + session}
	})
}

// attachRemoteCmd releases Bubble Tea's terminal to the command that attaches
// to a mission's session on the paired machine, and restores the board when
// it detaches. Inside tmux it runs nested, since the session belongs to
// another machine's tmux server and there is no client here to switch.
func (a *App) attachRemoteCmd(target api.AttachCommand, steal bool) tea.Cmd {
	argv := target.ArgvFor(steal)

	// The argv comes from this machine's daemon, which built it from the
	// configured remote command. It is passed literally, never through a shell.
	cmd := exec.CommandContext(a.ctx(), argv[0], argv[1:]...) // #nosec G204

	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return toastMsg{text: "attaching to the agent on " + target.Host + ": " + err.Error(), err: true}
		}
		return toastMsg{text: "returned from " + target.Host}
	})
}

func (a *App) createChild(parent mission.Mission, name, task string) tea.Cmd {
	return func() tea.Msg {
		ms, err := a.client.CreateMission(a.ctx(), api.CreateMissionRequest{ParentMissionID: parent.ID, Name: name, Prompt: task})
		if err != nil {
			return toastMsg{text: err.Error(), err: true}
		}
		started, err := a.client.SetStatus(a.ctx(), ms.ID, api.SetStatusRequest{To: mission.StatusActive})
		if err != nil {
			return toastMsg{text: "child " + string(ms.ID) + " created but launch failed: " + err.Error(), err: true}
		}
		return toastMsg{text: launchedToast(a.snapshot, started)}
	}
}
