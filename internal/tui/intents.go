package tui

import (
	"fmt"
	"os"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/mission"
	"time"
)

// handleIntent turns a view's intent into a dialog or a daemon call.
//
// Views emit intents and this decides what they mean, which keeps every keypress
// handler short and puts all the confirmation policy in one place.
func (a *App) handleIntent(msg tea.Msg) tea.Cmd {
	if cmd, handled := a.handleMRIntent(msg); handled {
		return cmd
	}

	if cmd, handled := a.handleNotificationIntent(msg); handled {
		return cmd
	}

	if cmd, handled := a.handleTemplateIntent(msg); handled {
		return cmd
	}

	if cmd, handled := a.handleMissionIntent(msg); handled {
		return cmd
	}

	return a.handleOperationIntent(msg)
}

// handleMissionIntent handles the intents concerning missions and the board.
func (a *App) handleMissionIntent(msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case copyMissionLogMsg:
		return a.copyMissionLog(m.Log), true
	case troubleshootMissionMsg:
		return a.troubleshootMission(m.Log), true
	case missionLogResultMsg:
		m.Log.status = m.Text
		if m.Troubleshoot {
			m.Log.queuing = false
			m.Log.queued = !m.Err
		}
		return emit(toastMsg{text: m.Text, err: m.Err}), true
	case missionLogMsg:
		a.modal = newMissionLog(m.Mission)

		return nil, true
	case childResultPickMsg:
		return a.showChildResult(m.Path), true
	case childResultsMsg:
		return a.showChildResults(m.Mission), true
	case childNameMsg:
		return a.showChildTask(m), true
	case childMissionMsg:
		return a.showChildForm(m.Parent), true
	case newMissionMsg:
		return a.showMissionForm(mission.Mission{}), true
	case editMissionMsg:
		return a.showMissionForm(m.Mission), true
	case deleteMissionMsg:
		return a.confirmDeleteMission(m.Mission), true
	case deletePlanMsg:
		a.showDeleteConfirm(m)

		return nil, true
	case finishPlanMsg:
		return a.handleFinishPlan(m), true
	case togglePlanMsg:
		return a.handleTogglePlan(m.Mission), true
	case toggleQueuedMsg:
		return a.handleToggleQueued(m.Mission), true
	case takeMissionMsg:
		return a.handleTake(m.Mission), true
	case takeFreshMsg:
		return a.confirmTakeFresh(m.Mission), true
	case sendMissionMsg:
		return a.handleSend(m.Mission), true
	case reviewMissionMsg:
		return a.showReviewForm(m.Mission), true
	case moveMissionMsg:
		return a.moveToLane(m.Mission, m.To), true
	case resumePromptMsg:
		a.showResumePrompt(m.Mission)

		return nil, true
	case reorderMsg:
		return a.handleReorder(m), true
	case submitMissionMsg:
		return a.handleMissionSubmit(m), true
	}

	return nil, false
}

// handleOperationIntent handles the intents concerning operations, debriefs, and filtering.
func (a *App) handleOperationIntent(msg tea.Msg) tea.Cmd {
	switch m := msg.(type) {
	case openDebriefMsg:
		return a.openDebriefCmd(m.Mission, api.DebriefAttach)
	case debriefOpenedMsg:
		return a.handleDebriefOpened(m)
	case messagePromptMsg:
		return a.showMessagePrompt(m.Mission)
	case filterPromptMsg:
		return a.showOperationFilter()
	case statusMenuMsg:
		return a.showStatusMenu(m.Mission)
	case setFilterMsg:
		a.board.SetFilter(m.OperationID)
	case newOperationMsg:
		return a.showOperationForm(mission.Operation{})
	case editOperationMsg:
		return a.showOperationForm(m.Operation)
	case deleteOperationMsg:
		return a.confirmDeleteOperation(m.Operation)
	case submitOperationMsg:
		return a.handleOperationSubmit(m)
	case focusOperationMsg:
		a.board.SetFilter(m.Operation.ID)
		a.active = tabBoard
	}

	return nil
}

// showMissionForm opens the mission editor.
//
// The form is built from the catalog already in hand so it draws immediately,
// and a fresh one is fetched behind it: a board left open overnight would
// otherwise keep offering the models it learned when it started.
func (a *App) showMissionForm(ms mission.Mission) tea.Cmd {
	form := newMissionForm(
		ms, a.snapshot.Operations, a.currentOperationID(), a.opts, a.snapshot.Limits, time.Now(),
	)

	if peer := a.snapshot.Peer; peer != nil {
		self := a.snapshot.Self
		form.setHosts(self.ID, peer.ID, a.snapshot.HostName(self.ID), a.snapshot.HostName(peer.ID), ms.Pin)
	}

	a.modal = form

	return a.fetchModels()
}

// showReviewForm opens the form that picks who reviews a mission.
//
// The refusals mirror the daemon's, so that the human is told why before
// filling in a form the daemon would then turn down.
func (a *App) showReviewForm(ms mission.Mission) tea.Cmd {
	var reason string

	switch {
	case ms.IsReview():
		reason = ms.Name + " is itself a review"
	case !ms.Launched():
		reason = ms.Name + " has not been launched, so there is nothing to review"
	case ms.Status.Terminal():
		reason = ms.Name + " is closed and its worktrees are gone"
	}

	if reason != "" {
		return emit(toastMsg{text: reason, err: true})
	}

	a.modal = newReviewForm(ms, a.opts, a.snapshot.Limits, time.Now())

	return a.fetchModels()
}

// showOperationForm opens the operation editor.
func (a *App) showOperationForm(operation mission.Operation) tea.Cmd {
	a.modal = newOperationForm(operation, a.opts)

	return nil
}

// handleMissionSubmit saves a created or edited mission.
func (a *App) handleMissionSubmit(msg submitMissionMsg) tea.Cmd {
	if msg.ReviewOf != "" {
		return a.createReview(msg)
	}

	if msg.ID == "" {
		return a.createMission(msg)
	}

	return a.updateMission(msg)
}

// handleOperationSubmit saves a created or edited operation.
func (a *App) handleOperationSubmit(msg submitOperationMsg) tea.Cmd {
	if msg.ID == "" {
		return a.createOperation(msg)
	}

	return a.updateOperation(msg)
}

// confirmDeleteMission asks the daemon what deleting would discard, then confirms.
//
// The question is asked first rather than after, because deleting a mission removes real
// worktrees and can throw away an agent's uncommitted work. A dialog that only says "are
// you sure" gives the human nothing to be sure about.
func (a *App) confirmDeleteMission(ms mission.Mission) tea.Cmd {
	if !ms.Launched() {
		// A mission still in briefing provisioned nothing, so there is nothing to enumerate.
		a.modal = newConfirm("Delete mission", fmt.Sprintf("Delete %q?\n\nIt was never launched.", ms.Name),
			"delete", true, a.deleteMissionCmd(ms, false))

		return nil
	}

	return a.fetchDeletePlan(ms)
}

// showDeleteConfirm presents what deleting a mission would discard.
func (a *App) showDeleteConfirm(msg deletePlanMsg) {
	lines := []string{fmt.Sprintf("Delete %q?", msg.Mission.Name)}

	if msg.Plan.SessionAlive {
		lines = append(lines, "", "Its agent is still running and will be stopped.")
	}

	if len(msg.Plan.Repos) > 0 {
		lines = append(lines, "", "Worktrees:")
		for _, repo := range msg.Plan.Repos {
			lines = append(lines, "  "+describeDisposition(repo))
		}
	}

	if len(msg.Plan.KeptBranches) > 0 {
		lines = append(lines, "", "These branches are kept: "+strings.Join(msg.Plan.KeptBranches, ", "))
	}

	confirm := "delete"

	if msg.Plan.NeedsForce {
		// Naming the loss explicitly, because this is the one case that is not
		// recoverable and the one most likely to be regretted.
		lines = append(lines, "",
			"Uncommitted changes will be lost. There is no way to get them back.")

		confirm = "discard and delete"
	}

	a.modal = newConfirm("Delete mission", strings.Join(lines, "\n"), confirm, true,
		a.deleteMissionCmd(msg.Mission, msg.Plan.NeedsForce))
}

// handleFinishPlan files a clean mission immediately and asks before either discarding
// uncommitted changes or leaving an unpushed branch behind.
func (a *App) handleFinishPlan(msg finishPlanMsg) tea.Cmd {
	if !msg.Plan.NeedsForce && len(msg.Plan.KeptBranches) == 0 {
		return a.setStatusRequest(msg.Mission.ID, api.SetStatusRequest{To: mission.StatusClosed, SkipMemory: msg.SkipMemory})
	}

	lines := []string{fmt.Sprintf("Finish %q?", msg.Mission.Name)}

	if len(msg.Plan.KeptBranches) > 0 {
		lines = append(lines, "", "These branches will be kept: "+
			strings.Join(msg.Plan.KeptBranches, ", "))
	}

	confirm := "finish"
	if msg.Plan.NeedsForce {
		lines = append(lines, "",
			"Uncommitted changes will be lost. There is no way to get them back.")
		confirm = "discard and finish"
	}

	a.modal = newConfirm("Finish mission", strings.Join(lines, "\n"), confirm, true,
		a.setStatusRequest(msg.Mission.ID, api.SetStatusRequest{To: mission.StatusClosed, Force: msg.Plan.NeedsForce, SkipMemory: msg.SkipMemory}))

	return nil
}

// describeDisposition renders one repo's fate in the delete dialog.
func describeDisposition(repo mission.RepoDisposition) string {
	switch repo.Action {
	case mission.ActionNeedsForce:
		return fmt.Sprintf("%s  uncommitted changes will be discarded", repo.Repo)
	case mission.ActionKeepBranch:
		return fmt.Sprintf("%s  %d commit(s), branch %s kept", repo.Repo, repo.Ahead, repo.Branch)
	case mission.ActionUnavailable:
		return fmt.Sprintf("%s  cannot be inspected: %s", repo.Repo, repo.Reason)
	default:
		return fmt.Sprintf("%s  nothing to lose", repo.Repo)
	}
}

// confirmDeleteOperation asks before deleting an operation and its missions.
func (a *App) confirmDeleteOperation(operation mission.Operation) tea.Cmd {
	active := a.snapshot.ActiveMissionsForOperation(operation.ID)
	total := a.snapshot.MissionsForOperation(operation.ID)

	lines := []string{fmt.Sprintf("Delete %q?", operation.Name)}

	if len(total) > 0 {
		lines = append(lines, "", fmt.Sprintf("This also deletes %d mission(s), %d of them unfinished.",
			len(total), len(active)))
		lines = append(lines, "Their worktrees and tmux sessions are left in place.")
	}

	// Force is needed only when unfinished missions would be swept up with it.
	force := len(active) > 0

	a.modal = newConfirm("Delete operation", strings.Join(lines, "\n"), "delete", true,
		a.deleteOperationCmd(operation, force))

	return nil
}

// handleTogglePlan flips plan mode, explaining when it cannot be flipped.
//
// On a mission that is running and still planning, the same key approves the
// plan: by then the flag is fixed, and what is left to decide about plan mode
// is when it ends.
func (a *App) handleTogglePlan(ms mission.Mission) tea.Cmd {
	if ms.Launched() && (ms.Planning() || ms.PlanFailed() || ms.ToolHandoffPending()) && !ms.Status.Terminal() {
		if ms.ToolHandoffPending() {
			a.modal = newConfirm("Retry tool handoff", "Continue the approved plan in "+string(ms.Tool)+"?", "retry", false, a.approvePlan(ms))
			return nil
		}
		if ms.PlanFailed() {
			a.modal = newConfirm("Retry Codex", "Retry the interrupted Codex launch or model handoff?", "retry", false, a.setStatus(ms.ID, mission.StatusActive, ""))
			return nil
		}
		if ms.Tool.PlanSwitchesItself() {
			return emit(toastMsg{
				text: "approve the plan in " + ms.Tool.String() + " itself: press enter to open it",
				err:  true,
			})
		}

		a.modal = newConfirm("Approve plan", approvePlanBody(ms), "approve", false, a.approvePlan(ms))

		return nil
	}

	if ms.Launched() {
		return emit(toastMsg{
			text: "plan mode is fixed once a mission has launched",
			err:  true,
		})
	}

	if !ms.Tool.SupportsPlanMode() {
		return emit(toastMsg{
			text: ms.Tool.String() + " has no plan mode",
			err:  true,
		})
	}

	return a.setPlanMode(ms, !ms.PlanMode)
}

// approvePlanBody says what approving a plan will do to the session.
func approvePlanBody(ms mission.Mission) string {
	lines := []string{"Approve " + ms.Name + "'s plan and start implementing it?"}

	if !ms.PlanPending {
		lines = append(lines, "", "q has not seen a finished plan from this agent yet.")
	}

	target := "the agent's default model"
	if ms.Model != "" {
		target = ms.Model
		if ms.Effort != "" {
			target += "/" + ms.Effort
		}
	}

	if ms.CrossToolPlan() {
		return strings.Join(append(lines, "", "Start a new "+string(ms.Tool)+" session on "+target+", with the approved plan and readable planning conversation."), "\n")
	}
	lines = append(lines, "",
		"The session restarts out of plan mode on "+target+", with the planning conversation intact.")

	return strings.Join(lines, "\n")
}

// handleToggleQueued flips whether q starts the mission on its own, explaining
// when there is nothing left to queue.
func (a *App) handleToggleQueued(ms mission.Mission) tea.Cmd {
	if ms.Launched() {
		return emit(toastMsg{
			text: "only a mission still in briefing can be queued",
			err:  true,
		})
	}

	return a.setQueued(ms, !ms.Queued)
}

// handleTake brings a mission to this machine, explaining when there is
// nothing to take.
func (a *App) handleTake(ms mission.Mission) tea.Cmd {
	// A pin to the other machine is undone by a take too, which is how a send
	// still waiting for its turn to end is called off.
	pinnedThere := a.snapshot.Peer != nil && ms.Pin == a.snapshot.Peer.ID
	if !pinnedThere && (a.snapshot.Elsewhere(ms) == "" || !ms.Launched()) {
		return emit(toastMsg{
			text: ms.Name + " is not running on the paired machine",
			err:  true,
		})
	}

	return a.takeMission(ms)
}

// confirmTakeFresh asks before starting a mission over, since its agent's
// conversation is discarded and any agent running for it here is stopped.
func (a *App) confirmTakeFresh(ms mission.Mission) tea.Cmd {
	switch {
	case !ms.Launched():
		return emit(toastMsg{text: ms.Name + " has not been launched", err: true})
	case ms.Status.Terminal():
		return emit(toastMsg{text: ms.Name + " is closed", err: true})
	}

	body := fmt.Sprintf("Start %q over on this machine?\n\n"+
		"Its agent's conversation is discarded and a new agent is started in the "+
		"same worktrees, given the brief. Changes in the worktrees are kept.", ms.Name)
	if where := a.snapshot.Elsewhere(ms); where != "" {
		body += "\n\nIt is taken from " + where + " first."
	} else if ms.TmuxSession != "" {
		body += "\n\nThe agent running for it here is stopped."
	}

	a.modal = newConfirm("Take fresh", body, "start fresh", true, a.takeMissionFresh(ms))

	return nil
}

// handleSend pins a mission to the paired machine, explaining when there is
// nowhere to send it or it is already there.
func (a *App) handleSend(ms mission.Mission) tea.Cmd {
	peer := a.snapshot.Peer

	switch {
	case peer == nil:
		return emit(toastMsg{text: "this q is not paired with another machine", err: true})
	case ms.Status.Terminal():
		return emit(toastMsg{text: ms.Name + " is closed", err: true})
	case ms.IsReview():
		return emit(toastMsg{text: "a review runs beside the mission it reviews", err: true})
	case ms.Pin == peer.ID && (!ms.Launched() || ms.Lease.Holder == peer.ID):
		return emit(toastMsg{text: ms.Name + " is already pinned to " + a.snapshot.HostName(peer.ID)})
	}

	return a.sendMission(ms)
}

// handleReorder computes the mission's new position and sends it.
func (a *App) handleReorder(msg reorderMsg) tea.Cmd {
	if msg.Target.ID == "" {
		return nil
	}
	if msg.Mission.ParentMissionID != "" {
		return a.reorderMission(msg.Mission, msg.Target.SiblingOrder)
	}
	return a.reorderMission(msg.Mission, msg.Target.Order)
}

// showResumePrompt asks what to tell an agent before putting it back to work.
//
// An empty answer is allowed and means "just move the card", which is why the prompt
// says so: sometimes the lane is wrong and the agent needs nothing.
func (a *App) showResumePrompt(ms mission.Mission) {
	hint := "sent to the live session; leave empty to only move the card"
	if ms.AgentState == mission.AgentDead {
		hint = "the session has ended, so this restarts the agent and resumes the conversation"
	}

	a.modal = newPrompt("Back to work: "+ms.Name, hint, "", true, true, func(text string) tea.Cmd {
		if strings.TrimSpace(text) == "" {
			return a.setStatus(ms.ID, mission.StatusActive, "")
		}

		return a.messageAgentCmd(ms.ID, text)
	})
}

// showMessagePrompt asks for text to send to a live agent.
func (a *App) showMessagePrompt(ms mission.Mission) tea.Cmd {
	a.modal = newPrompt("Message "+ms.Name, "delivered to the agent's live session", "", true, false,
		func(text string) tea.Cmd {
			return a.messageAgentCmd(ms.ID, text)
		})

	return nil
}

// showStatusMenu offers every lane, so a card can be moved straight to one.
//
// Stepping a card lane by lane with H and L is fine for one hop and tedious for two, and
// this is also the only way to reach a non-adjacent lane in a single decision.
func (a *App) showStatusMenu(ms mission.Mission) tea.Cmd {
	items := make([]listItem, 0, len(mission.Lanes))

	for _, lane := range mission.Lanes {
		item := listItem{Key: string(lane), Label: lane.Label()}

		switch {
		case lane == ms.Status:
			item.Detail = "current"
		case lane == mission.StatusActive && ms.Launched():
			item.Detail = "resumes the agent"
		case lane == mission.StatusActive:
			item.Detail = "launches the agent"
		case lane == mission.StatusClosed && ms.Launched():
			item.Detail = "stops agent and reclaims worktrees"
		}

		items = append(items, item)
	}

	a.modal = newList("Move "+ms.Name, "pick a lane", items, func(picked string) tea.Cmd {
		return a.moveToLane(ms, mission.Status(picked))
	})

	return nil
}

// moveToLane moves a mission to a chosen lane, taking the same route a lane-by-lane move
// would so the two cannot behave differently.
func (a *App) moveToLane(ms mission.Mission, to mission.Status) tea.Cmd {
	if to == ms.Status {
		return nil
	}

	// Follow the card, so the selection lands on it wherever it went.
	a.board.Follow(ms.ID)

	// Putting a launched mission back to work resumes an agent, which needs a message.
	if to == mission.StatusActive && ms.Launched() {
		return emit(resumePromptMsg{Mission: ms})
	}

	if to == mission.StatusClosed && ms.Launched() {
		if ms.Finish.Token != "" && ms.Finish.Phase != mission.FinishReady {
			a.modal = newList("Finish "+ms.Name, ms.Finish.Error, []listItem{
				{Key: "retry", Label: "Retry capture"},
				{Key: "skip", Label: "Finish without memory"},
				{Key: "cancel", Label: "Cancel finish"},
			}, func(picked string) tea.Cmd {
				switch picked {
				case "retry":
					return a.setStatusRequest(ms.ID, api.SetStatusRequest{To: mission.StatusClosed, RetryCapture: true})
				case "skip":
					return a.fetchFinishPlanWithMemory(ms, true)
				default:
					return a.setStatusRequest(ms.ID, api.SetStatusRequest{To: mission.StatusClosed, CancelFinish: true})
				}
			})
			return nil
		}
		return a.fetchFinishPlan(ms)
	}

	return a.setStatus(ms.ID, to, "")
}

// showOperationFilter offers the board's operation filter.
func (a *App) showOperationFilter() tea.Cmd {
	items := make([]listItem, 0, len(a.snapshot.Operations)+1)

	items = append(items, listItem{Key: "", Label: "all operations"})

	for _, operation := range a.snapshot.Operations {
		items = append(items, listItem{
			Key:      string(operation.ID),
			Label:    operation.Name,
			Detail:   fmt.Sprintf("%d mission(s)", len(a.snapshot.MissionsForOperation(operation.ID))),
			ColorIdx: operation.ColorIdx,
			Colored:  true,
		})
	}

	a.modal = newList("Filter board", "show only one operation", items, func(picked string) tea.Cmd {
		return emit(setFilterMsg{OperationID: mission.OperationID(picked)})
	})

	return nil
}

// handleDebriefOpened reports the outcome of opening a debrief, offering the next step
// when there is one.
func (a *App) handleDebriefOpened(msg debriefOpenedMsg) tea.Cmd {
	if msg.Result.NeedsRelaunch {
		a.modal = newConfirm("Session has ended",
			fmt.Sprintf("%q has no live session.\n\nRestart the agent and resume the conversation?\n"+
				"Its worktrees are untouched.", msg.Mission.Name),
			"restart", false,
			a.messageAgentCmd(msg.Mission.ID, ""))

		return nil
	}

	if msg.Attach && msg.Result.Remote != nil {
		return a.attachRemoteCmd(*msg.Result.Remote, msg.Steal)
	}

	if msg.Attach {
		return a.attachSessionCmd(msg.Result.Session, msg.Steal)
	}

	if msg.Result.AttachCommand != "" {
		return emit(toastMsg{text: "run: " + msg.Result.AttachCommand})
	}

	if len(msg.Result.Touched) == 0 {
		return emit(toastMsg{text: msg.Mission.Name + ": nothing changed yet"})
	}

	repos := make([]string, 0, len(msg.Result.Touched))
	for _, item := range msg.Result.Touched {
		repos = append(repos, item.Repo)
	}

	return emit(toastMsg{text: "opened " + msg.Mission.Name + " (" + strings.Join(repos, ", ") + ")"})
}

func (a *App) showChildForm(parent mission.Mission) tea.Cmd {
	a.modal = newPrompt("Child mission", "Name", "", false, false, func(name string) tea.Cmd {
		return emit(childNameMsg{Parent: parent, Name: name})
	})
	return nil
}

type childNameMsg struct {
	Parent mission.Mission
	Name   string
}

func (a *App) showChildTask(msg childNameMsg) tea.Cmd {
	a.modal = newPrompt("Child mission: "+msg.Name, fmt.Sprintf("Shared %s workspace · %s/%s/%s · ctrl+s starts", parentName(msg.Parent), msg.Parent.Tool, defaultLabel(msg.Parent.Model), defaultLabel(msg.Parent.Effort)), "", true, false, func(task string) tea.Cmd {
		return a.createChild(msg.Parent, msg.Name, task)
	})
	return nil
}

type childResultPickMsg struct{ Path string }

func (a *App) showChildResults(ms mission.Mission) tea.Cmd {
	if ms.ParentMissionID != "" {
		return a.showChildResult(ms.ResultPath)
	}
	var items []listItem
	for id, path := range ms.ChildReports {
		label := string(id)
		detail := "saved report"
		if child, ok := a.snapshot.Mission(id); ok {
			label = child.Name
			detail = string(child.Status)
		}
		items = append(items, listItem{Key: path, Label: label, Detail: detail})
	}
	if len(items) == 0 {
		return emit(toastMsg{text: "No child reports yet"})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	a.modal = newList("Child reports", "Select a report", items, func(path string) tea.Cmd { return emit(childResultPickMsg{Path: path}) })
	return nil
}
func (a *App) showChildResult(path string) tea.Cmd {
	if path == "" {
		return emit(toastMsg{text: "No child report yet"})
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return emit(toastMsg{text: "Could not read report: " + err.Error(), err: true})
	}
	report := newMissionLog(mission.Mission{})
	report.title, report.body = "Child report", string(data)
	a.modal = report
	return nil
}

func parentName(ms mission.Mission) string {
	if ms.Name != "" {
		return ms.Name
	}
	return string(ms.ID)
}

func defaultLabel(v string) string {
	if v == "" {
		return "default"
	}
	return v
}
