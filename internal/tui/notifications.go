package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/justinrush/q/internal/notify"
	"github.com/justinrush/q/internal/tui/keys"
	"github.com/justinrush/q/internal/tui/styles"
)

// Notifications is the list of notifications not yet acked, newest on top,
// with the selected one's detail beside it.
type Notifications struct {
	keys   keys.Notifications
	list   []notify.Notification
	width  int
	height int
	cursor int
	// label names a mission for display; the root model supplies it.
	label func(string) string

	lastClickTime   time.Time
	lastClickCursor int
}

// NewNotifications returns an empty notification view.
func NewNotifications(label func(string) string) *Notifications {
	return &Notifications{keys: keys.NewNotifications(), label: label, lastClickCursor: -1}
}

type notificationAction func(*Notifications) tea.Cmd

var notificationActions = map[string]notificationAction{
	keyUp:      (*Notifications).selectPrev,
	keyVimUp:   (*Notifications).selectPrev,
	keyDown:    (*Notifications).selectNext,
	keyVimDown: (*Notifications).selectNext,
	"g":        (*Notifications).selectFirst,
	"G":        (*Notifications).selectLast,
	keyEnter:   (*Notifications).run,
	"o":        (*Notifications).run,
	"v":        (*Notifications).show,
	keySpace:   (*Notifications).show,
	"a":        (*Notifications).ack,
	"d":        (*Notifications).ack,
	keyToggleX: (*Notifications).ack,
	"A":        (*Notifications).ackAll,
}

// SetList replaces the list.
func (v *Notifications) SetList(list []notify.Notification) {
	v.list = slices.Clone(list)
	notify.SortNewestFirst(v.list)
	v.clampCursor()
}

// Put adds or replaces one notification, keeping the newest on top. The
// cursor stays on the notification it was on, so a new arrival does not move
// the selection out from under a keypress.
func (v *Notifications) Put(n notify.Notification) {
	selected, hadSelection := v.Selected()
	if i := v.index(n.ID); i >= 0 {
		v.list[i] = n
	} else {
		v.list = append(v.list, n)
		notify.SortNewestFirst(v.list)
	}
	if hadSelection {
		v.cursor = max(0, v.index(selected.ID))
	}
}

// Remove drops one notification.
func (v *Notifications) Remove(id string) {
	if i := v.index(id); i >= 0 {
		v.list = slices.Delete(v.list, i, i+1)
		if i < v.cursor {
			v.cursor--
		}
		v.clampCursor()
	}
}

// Get returns one notification by id.
func (v *Notifications) Get(id string) (notify.Notification, bool) {
	if i := v.index(id); i >= 0 {
		return v.list[i], true
	}
	return notify.Notification{}, false
}

// Len is how many notifications are listed. A nil view has none, like the
// other tabs, whose titles are safe on a partly built App.
func (v *Notifications) Len() int {
	if v == nil {
		return 0
	}
	return len(v.list)
}

func (v *Notifications) index(id string) int {
	return slices.IndexFunc(v.list, func(n notify.Notification) bool { return n.ID == id })
}

func (v *Notifications) clampCursor() {
	v.cursor = clamp(v.cursor, max(0, len(v.list)-1))
}

// Selected returns the focused notification.
func (v *Notifications) Selected() (notify.Notification, bool) {
	if len(v.list) == 0 {
		return notify.Notification{}, false
	}
	return v.list[clamp(v.cursor, len(v.list)-1)], true
}

// SetSize records the terminal size.
func (v *Notifications) SetSize(width, height int) { v.width, v.height = width, height }

// Update handles a keypress.
func (v *Notifications) Update(msg tea.KeyMsg) tea.Cmd {
	if handler, ok := notificationActions[msg.String()]; ok {
		return handler(v)
	}
	return nil
}

// HandleMouse selects on click, runs on double-click, and scrolls on wheel.
func (v *Notifications) HandleMouse(msg tea.MouseMsg, x, y int) tea.Cmd {
	switch {
	case y < 0:
		return nil
	case msg.Button == tea.MouseButtonWheelUp:
		return v.selectPrev()
	case msg.Button == tea.MouseButtonWheelDown:
		return v.selectNext()
	case msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft:
		return nil
	}
	// Row 0 is the heading.
	row := y - 1
	if x >= v.listWidth() || row < 0 || row >= len(v.list) {
		return nil
	}
	v.cursor = row
	now := time.Now()
	if v.lastClickCursor == row && now.Sub(v.lastClickTime) < 400*time.Millisecond {
		v.lastClickTime, v.lastClickCursor = time.Time{}, -1
		return v.run()
	}
	v.lastClickTime, v.lastClickCursor = now, row
	return nil
}

// Help returns the view's bindings.
func (v *Notifications) Help() []key.Binding { return v.keys.ShortHelp() }

// FullHelp returns the view's grouped bindings.
func (v *Notifications) FullHelp() [][]key.Binding { return v.keys.FullHelp() }

// Title names the view, with a count so pending notifications show from any tab.
func (v *Notifications) Title() string {
	if v.Len() == 0 {
		return "Notifications"
	}
	return fmt.Sprintf("Notifications (%d)", v.Len())
}

func (v *Notifications) selectPrev() tea.Cmd {
	v.cursor = clamp(v.cursor-1, max(0, len(v.list)-1))
	return nil
}
func (v *Notifications) selectNext() tea.Cmd {
	v.cursor = clamp(v.cursor+1, max(0, len(v.list)-1))
	return nil
}
func (v *Notifications) selectFirst() tea.Cmd { v.cursor = 0; return nil }
func (v *Notifications) selectLast() tea.Cmd  { v.cursor = max(0, len(v.list)-1); return nil }

func (v *Notifications) withSelected(fn func(notify.Notification) tea.Msg) tea.Cmd {
	n, ok := v.Selected()
	if !ok {
		return nil
	}
	return emit(fn(n))
}

func (v *Notifications) run() tea.Cmd {
	return v.withSelected(func(n notify.Notification) tea.Msg { return runNotificationMsg{Notification: n} })
}

func (v *Notifications) show() tea.Cmd {
	return v.withSelected(func(n notify.Notification) tea.Msg { return showNotificationMsg{Notification: n} })
}

func (v *Notifications) ack() tea.Cmd {
	return v.withSelected(func(n notify.Notification) tea.Msg { return ackNotificationMsg{ID: n.ID} })
}

func (v *Notifications) ackAll() tea.Cmd { return emit(ackAllNotificationsMsg{}) }

func (v *Notifications) listWidth() int { return max(30, v.width*listPaneRatio/100) }

// View renders the list and the selected notification's detail.
func (v *Notifications) View() string {
	if len(v.list) == 0 {
		return styles.CardDetail.Render("No notifications.\n\n" +
			"Missions and scripts raise them with q notify add; each pops up once\n" +
			"and stays here, newest first, until you ack it.")
	}
	listWidth := v.listWidth()
	detailWidth := v.width - listWidth - 2
	if detailWidth < 20 {
		return v.renderList(v.width)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, v.renderList(listWidth), "  ", v.renderDetail(detailWidth))
}

func (v *Notifications) renderList(width int) string {
	rows := []string{styles.LaneHeaderFocused.Render("NOTIFICATIONS")}
	visible := max(1, v.height-1)
	// Keep the cursor on screen by scrolling the window with it.
	start := max(0, v.cursor-visible+1)
	end := min(len(v.list), start+visible)
	for i := start; i < end; i++ {
		rows = append(rows, v.renderRow(i, v.list[i], width))
	}
	return strings.Join(rows, "\n")
}

func (v *Notifications) renderRow(i int, n notify.Notification, width int) string {
	age := shortDuration(time.Since(n.CreatedAt))
	marker := "  "
	if !n.Seen() {
		marker = "● "
	}
	title := styles.Truncate(n.Title, max(1, width-lipgloss.Width(marker)-len(age)-4))
	pad := max(1, width-2-lipgloss.Width(marker)-lipgloss.Width(title)-len(age))
	line := marker + title + strings.Repeat(" ", pad) + styles.CardDetail.Render(age)
	if i == clamp(v.cursor, len(v.list)-1) {
		return lipgloss.NewStyle().Foreground(styles.Accent).Bold(true).Render("▸ " + line)
	}
	return "  " + line
}

func (v *Notifications) renderDetail(width int) string {
	n, _ := v.Selected()
	meta := n.CreatedAt.Local().Format("Mon Jan 2 15:04")
	if src := v.label(n.Source); src != "" {
		meta += " · from " + src
	}
	rows := []string{
		styles.ModalTitle.Render(ansi.Hardwrap(n.Title, width, true)),
		styles.CardDetail.Render(styles.Truncate(meta, width)),
	}
	if n.Body != "" {
		rows = append(rows, "", ansi.Hardwrap(n.Body, width, true))
	}
	rows = append(rows, "", styles.FieldLabel.Render(styles.Truncate(actionLabel(n.Action), width)))
	if n.Action.Kind == notify.ActionText {
		rows = append(rows, "", ansi.Hardwrap(n.Action.Text, width, true))
	}
	out := strings.Join(rows, "\n")
	// Long text is cut to the pane; enter opens it in a scrolling viewer.
	if lines := strings.Split(out, "\n"); len(lines) > v.height && v.height > 1 {
		out = strings.Join(append(lines[:v.height-1], styles.CardDetail.Render("… enter to read all")), "\n")
	}
	return out
}
