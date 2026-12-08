package tui

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/justinrush/q/internal/notify"
	"github.com/justinrush/q/internal/tui/styles"
)

// notificationModal is one notification, popped up or reopened from the list.
//
// Running the action does not close it here: the root model swaps it for
// whatever the action opens in the same update, so the popup queue cannot slip
// the next notification in between.
type notificationModal struct {
	n      notify.Notification
	source string
}

func newNotificationModal(n notify.Notification, source string) *notificationModal {
	return &notificationModal{n: n, source: source}
}

// Update implements modal.
func (m *notificationModal) Update(msg tea.KeyMsg) (modal, tea.Cmd) {
	switch msg.String() {
	case keyEnter, "o":
		return m, emit(runNotificationMsg{Notification: m.n})
	case "a", "d", "x":
		return nil, emit(ackNotificationMsg{ID: m.n.ID})
	case keyEsc, keyQuit:
		return nil, emit(modalDismissed{})
	}
	return m, nil
}

// View implements modal.
func (m *notificationModal) View(width, height int) string {
	inner := max(20, min(72, width-styles.Modal.GetHorizontalFrameSize()-4))
	meta := shortDuration(time.Since(m.n.CreatedAt)) + " ago"
	if m.source != "" {
		meta += " · from " + m.source
	}
	rows := []string{
		styles.ModalTitle.Render(ansi.Hardwrap(m.n.Title, inner, true)),
		styles.CardDetail.Render(styles.Truncate(meta, inner)),
	}
	if m.n.Body != "" {
		rows = append(rows, "", ansi.Hardwrap(m.n.Body, inner, true))
	}
	rows = append(rows, "",
		styles.FieldLabel.Render(styles.Truncate(actionLabel(m.n.Action), inner)),
		"",
		styles.Footer.Render(ansi.Hardwrap("enter "+actionVerb(m.n.Action.Kind)+" · a ack · esc keep for later", inner, true)),
	)
	return center(styles.Modal.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)), width, height)
}

// actionVerb is what enter does, for footers.
func actionVerb(kind notify.ActionKind) string {
	switch kind {
	case notify.ActionWeb:
		return "open in browser"
	case notify.ActionMission:
		return "open mission"
	default:
		return "read"
	}
}

// actionLabel says where the action leads.
func actionLabel(a notify.Action) string {
	switch a.Kind {
	case notify.ActionWeb:
		return "→ " + a.URL
	case notify.ActionMission:
		return "→ mission " + a.MissionID
	default:
		return "→ " + firstLine(a.Text)
	}
}

// textViewer shows a text action in full, scrolling when it overflows.
type textViewer struct {
	title    string
	body     string
	viewport viewport.Model
}

func newTextViewer(title, body string) *textViewer {
	return &textViewer{title: title, body: body, viewport: viewport.New(1, 1)}
}

// Update implements modal.
func (m *textViewer) Update(msg tea.KeyMsg) (modal, tea.Cmd) {
	switch msg.String() {
	case keyEsc, keyQuit, keyEnter:
		return nil, emit(modalDismissed{})
	case "g":
		m.viewport.GotoTop()
	case "G":
		m.viewport.GotoBottom()
	default:
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd
	}
	return m, nil
}

// View implements modal.
func (m *textViewer) View(width, height int) string {
	inner := max(1, width-styles.Modal.GetHorizontalFrameSize()-2)
	footer := styles.Footer.Render(ansi.Hardwrap("↑/k ↓/j scroll · g/G top/end · esc close", inner, true))
	content := ansi.Hardwrap(strings.ReplaceAll(m.body, "\t", "    "), inner, true)
	// Short text gets a short box rather than a screen-high one.
	rows := max(1, min(lipgloss.Height(content), height-styles.Modal.GetVerticalFrameSize()-3-lipgloss.Height(footer)))
	if m.viewport.Width != inner || m.viewport.Height != rows {
		m.viewport.Width, m.viewport.Height = inner, rows
		m.viewport.SetContent(content)
	}
	return center(styles.Modal.Render(lipgloss.JoinVertical(lipgloss.Left,
		styles.ModalTitle.Render(styles.Truncate(m.title, inner)), "",
		m.viewport.View(), "",
		footer,
	)), width, height)
}
