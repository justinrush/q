package tui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/notify"
)

// Notification messages.
type (
	// notificationsMsg carries the whole list, fetched on start and reconnect.
	notificationsMsg struct{ List []notify.Notification }
	// runNotificationMsg asks to run a notification's action.
	runNotificationMsg struct{ Notification notify.Notification }
	// showNotificationMsg asks to reopen a notification's modal from the list.
	showNotificationMsg struct{ Notification notify.Notification }
	// ackNotificationMsg asks to ack one notification.
	ackNotificationMsg struct{ ID string }
	// ackAllNotificationsMsg asks to confirm acking every notification.
	ackAllNotificationsMsg struct{}
)

// enqueuePopup queues a notification to pop up, once. The queue is the
// board's modal mutex: Update runs on one goroutine, so a FIFO drained only
// while no modal is open is enough to keep a pop-up from replacing a form.
func (a *App) enqueuePopup(n notify.Notification) {
	if n.Seen() || slices.Contains(a.popQueue, n.ID) {
		return
	}
	a.popQueue = append(a.popQueue, n.ID)
}

// drainPopups shows the next queued notification when nothing else is up.
//
// It runs after every message, which is what makes it wait on every way a
// modal can close: dismissed, acted on, or replaced by what it opened.
func (a *App) drainPopups() tea.Cmd {
	for a.modal == nil && len(a.popQueue) > 0 {
		id := a.popQueue[0]
		a.popQueue = a.popQueue[1:]

		n, ok := a.notifications.Get(id)
		// Acked meanwhile, or popped up by another board while this one waited.
		if !ok || n.Seen() {
			continue
		}
		a.modal = newNotificationModal(n, a.missionLabel(n.Source))
		return a.markNotificationSeen(id)
	}
	return nil
}

// missionLabel names a mission for display, falling back to its id.
func (a *App) missionLabel(id string) string {
	if id == "" {
		return ""
	}
	if ms, ok := a.snapshot.Mission(mission.MissionID(id)); ok && ms.Name != "" {
		return ms.Name
	}
	return id
}

// applyNotificationEvent folds one notification event into the model.
func (a *App) applyNotificationEvent(event api.Event) tea.Cmd {
	var ev api.NotificationEvent
	if err := event.Decode(&ev); err != nil {
		return nil
	}
	if ev.Notification != nil {
		a.notifications.Put(*ev.Notification)
		a.enqueuePopup(*ev.Notification)
	}
	for _, id := range ev.Deleted {
		a.notifications.Remove(id)
		// Acked elsewhere while on screen: nothing is left to act on.
		if open, ok := a.modal.(*notificationModal); ok && open.n.ID == id {
			a.modal = nil
		}
	}
	return nil
}

// applyNotifications replaces the list, queueing any that have never popped
// up: those raised while no board was open appear the next time one is.
func (a *App) applyNotifications(list []notify.Notification) {
	a.notifications.SetList(list)
	for _, n := range slices.Backward(list) {
		a.enqueuePopup(n)
	}
}

// handleNotificationIntent handles the intents concerning notifications.
func (a *App) handleNotificationIntent(msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case notificationsMsg:
		a.applyNotifications(m.List)
		return nil, true
	case runNotificationMsg:
		return a.runNotification(m.Notification), true
	case showNotificationMsg:
		a.modal = newNotificationModal(m.Notification, a.missionLabel(m.Notification.Source))
		return nil, true
	case ackNotificationMsg:
		return a.ackNotification(m.ID), true
	case ackAllNotificationsMsg:
		if a.notifications.Len() == 0 {
			return nil, true
		}
		a.modal = newConfirm("Ack all notifications",
			"Remove every notification from the list?", "ack all", true, a.ackNotification(""))
		return nil, true
	}
	return nil, false
}

// runNotification performs a notification's action. Whatever it opens takes
// the modal slot in this same update, so no queued pop-up can land first.
func (a *App) runNotification(n notify.Notification) tea.Cmd {
	if _, ok := a.modal.(*notificationModal); ok {
		a.modal = nil
	}
	switch n.Action.Kind {
	case notify.ActionText:
		a.modal = newTextViewer(n.Title, n.Action.Text)
		return nil
	case notify.ActionWeb:
		return openURL(n.Action.URL)
	case notify.ActionMission:
		ms, ok := a.snapshot.Mission(mission.MissionID(n.Action.MissionID))
		if !ok {
			return emit(toastMsg{text: "mission " + n.Action.MissionID + " no longer exists", err: true})
		}
		// The same choice the board makes on enter: a mission still in
		// briefing has no session, so its editor is what there is to open.
		if !ms.Launched() {
			return a.showMissionForm(ms)
		}
		return a.openDebriefCmd(ms, api.DebriefAttach)
	}
	return emit(toastMsg{text: "unknown notification action " + string(n.Action.Kind), err: true})
}

// fetchNotifications loads the list. A failure is silent, as with the MR
// board: an older daemon simply has none, and events fill in the rest.
func (a *App) fetchNotifications() tea.Cmd {
	return func() tea.Msg {
		list, err := a.client.ListNotifications(a.ctx())
		if err != nil {
			return nil
		}
		return notificationsMsg{List: list}
	}
}

func (a *App) markNotificationSeen(id string) tea.Cmd {
	return func() tea.Msg {
		// Losing this only means the notification may pop up again later.
		_, _ = a.client.MarkNotificationSeen(a.ctx(), id)
		return nil
	}
}

// ackNotification acks one notification, or all of them when id is empty.
// The list updates from the event the daemon broadcasts.
func (a *App) ackNotification(id string) tea.Cmd {
	return func() tea.Msg {
		var err error
		if id == "" {
			_, err = a.client.AckAllNotifications(a.ctx())
		} else {
			_, err = a.client.AckNotification(a.ctx(), id)
		}
		if err != nil {
			return toastMsg{text: "ack: " + err.Error(), err: true}
		}
		return nil
	}
}
