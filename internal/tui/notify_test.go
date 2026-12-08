package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/notify"
)

func testNotification(id string, age time.Duration, action notify.Action) notify.Notification {
	return notify.Notification{
		Input:     notify.Input{Title: "title " + id, Action: action},
		ID:        id,
		CreatedAt: time.Now().Add(-age),
	}
}

func textNotification(id string, age time.Duration) notify.Notification {
	return testNotification(id, age, notify.Action{Kind: notify.ActionText, Text: "text " + id})
}

// notifyApp is a board with no daemon behind it: these tests exercise the
// model, and the commands it returns are inspected rather than run.
func notifyApp(t *testing.T) *App {
	t.Helper()
	a := New(nil, Options{})
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return a
}

func notificationStreamMsg(t *testing.T, a *App, ev api.NotificationEvent) streamEventMsg {
	t.Helper()
	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return streamEventMsg{Stream: a.stream, Event: api.Event{Name: api.EventNotification, Data: data}}
}

func raise(t *testing.T, a *App, n notify.Notification) {
	t.Helper()
	a.Update(notificationStreamMsg(t, a, api.NotificationEvent{Notification: &n}))
}

func popupID(a *App) string {
	if m, ok := a.modal.(*notificationModal); ok {
		return m.n.ID
	}
	return ""
}

// The whole point of the queue: a notification must never replace a form the
// human is in the middle of, and must appear once that form is gone.
func TestNotificationWaitsForTheOpenModal(t *testing.T) {
	a := notifyApp(t)
	a.modal = newConfirm("Busy", "a form is open", "ok", false, nil)

	raise(t, a, textNotification("ntf_1", 0))
	if _, ok := a.modal.(*confirmModal); !ok {
		t.Fatalf("notification replaced the open modal: %T", a.modal)
	}

	a.Update(keyMsg("n")) // dismiss the confirm
	if popupID(a) != "ntf_1" {
		t.Fatalf("notification did not pop up after the modal closed: %T", a.modal)
	}
}

func TestNotificationsPopUpOneAtATimeInArrivalOrder(t *testing.T) {
	a := notifyApp(t)
	raise(t, a, textNotification("ntf_1", 0))
	raise(t, a, textNotification("ntf_2", 0))

	if popupID(a) != "ntf_1" {
		t.Fatalf("first popup = %q", popupID(a))
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if popupID(a) != "ntf_2" {
		t.Fatalf("second popup = %q", popupID(a))
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.modal != nil {
		t.Fatalf("queue should be empty, modal = %T", a.modal)
	}
	// Esc keeps them for later.
	if a.notifications.Len() != 2 {
		t.Fatalf("esc should leave notifications listed, have %d", a.notifications.Len())
	}
}

func TestPopupSkipsNotificationsAckedWhileQueued(t *testing.T) {
	a := notifyApp(t)
	a.modal = newConfirm("Busy", "", "ok", false, nil)
	raise(t, a, textNotification("ntf_1", 0))
	raise(t, a, textNotification("ntf_2", 0))
	a.Update(notificationStreamMsg(t, a, api.NotificationEvent{Deleted: []string{"ntf_1"}}))

	a.Update(keyMsg("n"))
	if popupID(a) != "ntf_2" {
		t.Fatalf("popup = %q, want ntf_2", popupID(a))
	}
}

func TestSeenNotificationsDoNotPopUpAgain(t *testing.T) {
	a := notifyApp(t)
	seen := textNotification("ntf_seen", time.Hour)
	seen.SeenAt = time.Now()
	unseenOld := textNotification("ntf_old", 2*time.Hour)
	unseenNew := textNotification("ntf_new", time.Minute)

	a.Update(notificationsMsg{List: []notify.Notification{unseenNew, seen, unseenOld}})
	if popupID(a) != "ntf_old" {
		t.Fatalf("oldest unseen should pop first, got %q", popupID(a))
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if popupID(a) != "ntf_new" {
		t.Fatalf("then the newer one, got %q", popupID(a))
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.modal != nil {
		t.Fatalf("a seen notification popped up: %T", a.modal)
	}
}

// Two boards both queue a new notification; the one that waits behind a form
// must skip it once the other has popped it up and the seen event arrives.
func TestNotificationSeenElsewhereIsSkipped(t *testing.T) {
	a := notifyApp(t)
	a.modal = newConfirm("Busy", "", "ok", false, nil)
	n := textNotification("ntf_1", 0)
	raise(t, a, n)
	n.SeenAt = time.Now()
	raise(t, a, n)

	a.Update(keyMsg("n"))
	if a.modal != nil {
		t.Fatalf("notification seen on another board popped up: %T", a.modal)
	}
}

func TestAckFromPopupEmitsAckAndClosesIt(t *testing.T) {
	a := notifyApp(t)
	raise(t, a, textNotification("ntf_1", 0))

	next, cmd := a.modal.Update(keyMsg("a"))
	if next != nil {
		t.Fatal("ack should close the popup")
	}
	if msg, ok := cmd().(ackNotificationMsg); !ok || msg.ID != "ntf_1" {
		t.Fatalf("ack emitted %#v", cmd())
	}
}

// Running an action from a popup hands the modal slot straight to what the
// action opens, so a queued notification cannot jump in between.
func TestTextActionOpensTheViewerBeforeTheNextPopup(t *testing.T) {
	a := notifyApp(t)
	raise(t, a, textNotification("ntf_1", 0))
	raise(t, a, textNotification("ntf_2", 0))

	_, cmd := a.Update(enterKey())
	a.Update(cmd())
	viewer, ok := a.modal.(*textViewer)
	if !ok || viewer.body != "text ntf_1" {
		t.Fatalf("modal = %T, want the text viewer for ntf_1", a.modal)
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if popupID(a) != "ntf_2" {
		t.Fatalf("next popup = %q", popupID(a))
	}
}

func TestMissionActionOpensLikeTheBoard(t *testing.T) {
	a := New(nil, Options{})
	launched := launchedMission(mission.ToolClaude, mission.StatusActive)
	draft := testMission("ms_draft", "Draft", "op_1", mission.StatusBriefing)
	a.snapshot.Missions = []mission.Mission{launched, draft}

	cmd := a.runNotification(testNotification("ntf_1", 0, notify.Action{Kind: notify.ActionMission, MissionID: string(launched.ID)}))
	if cmd == nil || a.modal != nil {
		t.Fatalf("launched mission should open its debrief, modal = %T", a.modal)
	}

	a.runNotification(testNotification("ntf_2", 0, notify.Action{Kind: notify.ActionMission, MissionID: string(draft.ID)}))
	if _, ok := a.modal.(*missionForm); !ok {
		t.Fatalf("draft mission should open its editor, modal = %T", a.modal)
	}

	a.modal = nil
	cmd = a.runNotification(testNotification("ntf_3", 0, notify.Action{Kind: notify.ActionMission, MissionID: "ms_gone"}))
	if toast, ok := cmd().(toastMsg); !ok || !toast.err {
		t.Fatalf("missing mission should toast an error, got %#v", cmd())
	}
}

func TestAckedElsewhereClosesTheOpenPopup(t *testing.T) {
	a := notifyApp(t)
	raise(t, a, textNotification("ntf_1", 0))
	a.Update(notificationStreamMsg(t, a, api.NotificationEvent{Deleted: []string{"ntf_1"}}))
	if a.modal != nil {
		t.Fatalf("popup for an acked notification stayed open: %T", a.modal)
	}
}

func TestNotificationListIsNewestFirstAndKeepsTheCursor(t *testing.T) {
	v := NewNotifications(func(s string) string { return s })
	v.SetList([]notify.Notification{
		textNotification("ntf_old", 2*time.Hour),
		textNotification("ntf_new", time.Minute),
		textNotification("ntf_mid", time.Hour),
	})
	var order []string
	for _, n := range v.list {
		order = append(order, n.ID)
	}
	if strings.Join(order, ",") != "ntf_new,ntf_mid,ntf_old" {
		t.Fatalf("order = %v", order)
	}

	v.Update(keyMsg("j")) // on ntf_mid
	v.Put(textNotification("ntf_newest", 0))
	if sel, _ := v.Selected(); sel.ID != "ntf_mid" || v.list[0].ID != "ntf_newest" {
		t.Fatalf("selected %q, top %q", sel.ID, v.list[0].ID)
	}

	v.Remove("ntf_newest")
	if sel, _ := v.Selected(); sel.ID != "ntf_mid" {
		t.Fatalf("after remove selected %q", sel.ID)
	}
	if v.Title() != "Notifications (3)" {
		t.Fatalf("title = %q", v.Title())
	}
}

func TestNotificationListKeysEmitIntents(t *testing.T) {
	v := NewNotifications(func(s string) string { return s })
	v.SetList([]notify.Notification{textNotification("ntf_1", 0)})

	if msg, ok := v.Update(enterKey())().(runNotificationMsg); !ok || msg.Notification.ID != "ntf_1" {
		t.Fatal("enter should run the action")
	}
	if msg, ok := v.Update(keyMsg("a"))().(ackNotificationMsg); !ok || msg.ID != "ntf_1" {
		t.Fatal("a should ack")
	}
	if _, ok := v.Update(keyMsg("v"))().(showNotificationMsg); !ok {
		t.Fatal("v should show the popup")
	}
	if _, ok := v.Update(keyMsg("A"))().(ackAllNotificationsMsg); !ok {
		t.Fatal("A should ask to ack all")
	}
}

func TestEveryNotificationBindingHasAHandler(t *testing.T) {
	v := NewNotifications(nil)
	for _, group := range v.keys.FullHelp() {
		for _, b := range group {
			for _, k := range b.Keys() {
				if _, ok := notificationActions[k]; !ok {
					t.Errorf("key %q is bound to %q but has no handler", k, b.Help().Key)
				}
			}
		}
	}
	if _, ok := notificationActions[v.keys.Last.Keys()[0]]; !ok {
		t.Error("G has no handler")
	}
}

func TestNotificationsTabIsReachableAndRenders(t *testing.T) {
	a := notifyApp(t)
	a.Update(keyMsg("!"))
	if a.active != tabNotifications {
		t.Fatalf("! did not switch tabs, active = %v", a.active)
	}
	if !strings.Contains(a.View(), "No notifications") {
		t.Fatal("empty state missing")
	}
	n := textNotification("ntf_1", 0)
	n.SeenAt = time.Now()
	a.Update(notificationsMsg{List: []notify.Notification{n}})
	if view := a.View(); !strings.Contains(view, "title ntf_1") || !strings.Contains(view, "Notifications (1)") {
		t.Fatalf("list not rendered:\n%s", view)
	}
}
