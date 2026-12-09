package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/tui/keys"
	"github.com/justinrush/q/internal/tui/styles"
)

// Timings.
const (
	// tickInterval is how often the model checks its own liveness and re-renders
	// relative timestamps.
	tickInterval = 5 * time.Second
	// streamSilentAfter is how long without an event before the header says the
	// connection looks dead.
	//
	// The daemon sends a heartbeat every fifteen seconds, so silence past this means
	// the socket died without telling us.
	streamSilentAfter = 25 * time.Second
	// toastLife is how long a transient message stays on screen.
	toastLife = 4 * time.Second
	// helpDescWidth is the width of a description cell in the help overlay.
	helpDescWidth = 17
)

// tab identifies a view.
type tab int

// The views.
const (
	tabBoard tab = iota
	tabOperations
	tabMRs
	tabTemplates
	tabNotifications
	tabCount
)

// Options are the parts of q's configuration the board needs.
//
// The board is a client of the daemon and does not read the config file itself;
// cmd/q resolves these and hands them over, which is what keeps the TUI
// testable without a home directory.
type Options struct {
	Features     Features
	SaveFeatures func(context.Context, Features) error
	// AttachBin enables foreground attachment using this tmux executable.
	AttachBin string
	// Repos bounds the checkout search behind the repo picker.
	Repos git.ScanOptions
	// DefaultTool is the agent a new mission starts with.
	DefaultTool mission.Tool
	// Review is the reviewer the review form starts on.
	Review ReviewDefaults
	// Models is what each agent says it can run. It arrives from the daemon
	// rather than from configuration, and is empty until the first fetch lands,
	// which the form renders as "the agent's own default" rather than as an
	// agent that offers nothing.
	Models map[mission.Tool]mission.ModelSet
	// Horizontal starts the board with lanes drawn as rows rather than columns.
	Horizontal bool
	// SaveGitLabInstance adds or replaces a GitLab instance in the config file
	// and restarts the daemon. Nil disables adding instances from the board.
	SaveGitLabInstance func(context.Context, GitLabInstance) error
	// Templates are the prompt templates offered when starting a mission on
	// an MR, in the order the Templates tab lists them.
	Templates []PromptTemplate
	// SaveTemplates replaces the prompt templates in the config file. Nil
	// disables editing them from the board.
	SaveTemplates func(context.Context, []PromptTemplate) error
}

// GitLabInstance is an instance as the add-instance form collects it.
type GitLabInstance struct {
	Name     string
	URL      string
	Refresh  time.Duration
	TokenEnv string
}

// ReviewDefaults name the agent a review is offered with. Every field is
// optional: an unset tool means "a different agent from the one reviewed", and
// an unset model or effort means that agent's own.
type ReviewDefaults struct {
	Tool   mission.Tool
	Model  string
	Effort string
}

// withDefaults fills in anything cmd/q left unset.
func (o Options) withDefaults() Options {
	if o.DefaultTool == "" {
		o.DefaultTool = mission.DefaultTool
	}

	return o
}

// App is the root model.
type App struct {
	client *api.Client
	keys   keys.Global
	opts   Options

	board      *Board
	operations *Operations
	mrs        *MRBoard
	templates  *Templates
	// notifications is the notification list and its tab.
	notifications *Notifications
	active        tab

	modal modal
	toast toast
	// popQueue holds the ids of notifications waiting to pop up, oldest first.
	// drainPopups shows them one at a time, only while no other modal is open.
	popQueue []string

	snapshot mission.Snapshot
	// remote is the state of the pairing with another q, zero when there is none.
	remote api.RemoteStatus
	width  int
	height int

	// events carries frames from the SSE reader goroutine.
	events chan tea.Msg
	// stream identifies the reader goroutine whose frames are current. A
	// superseded goroutine's frames are dropped, so the connection a reconnect
	// replaced cannot report itself down and undo the one that replaced it.
	stream int
	// stopStream unwinds the previous reader goroutine when a new one starts.
	stopStream context.CancelFunc
	// lastEvent is when the stream last said anything, heartbeats included.
	lastEvent time.Time
	// streamDown reports that the event stream is not currently connected.
	streamDown bool
	// downSince is when the stream went down, reported in the header so a board
	// that has quietly stopped updating cannot be mistaken for a quiet one.
	downSince time.Time
	// streamErr is the last reason the stream ended, so a repeated failure is not
	// reported repeatedly.
	streamErr string
	// reconnectIn backs off repeated reconnection attempts.
	reconnectIn time.Duration
}

// toast is a transient message shown in the header.
type toast struct {
	text  string
	err   bool
	until time.Time
}

// New returns the root model.
func New(c *api.Client, opts Options) *App {
	board := NewBoard()
	board.SetHorizontal(opts.Horizontal)
	board.nestedMissions = opts.Features.NestedMissions

	a := &App{
		client:      c,
		keys:        keys.NewGlobal(),
		opts:        opts.withDefaults(),
		board:       board,
		operations:  NewOperations(),
		mrs:         NewMRBoard(),
		templates:   NewTemplates(opts.Templates),
		events:      make(chan tea.Msg, 64),
		lastEvent:   time.Now(),
		reconnectIn: 500 * time.Millisecond,
	}
	a.notifications = NewNotifications(a.missionLabel)

	return a
}

// Init implements tea.Model.
func (a *App) Init() tea.Cmd {
	return tea.Batch(
		a.fetchSnapshot(),
		a.fetchModels(),
		a.fetchGitLab(),
		a.fetchNotifications(),
		a.startStream(),
		a.listen(),
		tea.Tick(tickInterval, func(time.Time) tea.Msg { return tickMsg{} }),
	)
}

// Internal messages.
type (
	// tickMsg drives liveness checks and relative-time redraws.
	tickMsg struct{}
	// snapshotMsg carries a full state fetch.
	snapshotMsg struct{ Snapshot mission.Snapshot }
	// modelsMsg carries the model catalog. It is fetched separately from the
	// snapshot because it changes on the order of hours rather than seconds.
	modelsMsg struct {
		Models map[mission.Tool]mission.ModelSet
	}
	// streamEventMsg carries one decoded event from the daemon.
	streamEventMsg struct {
		Stream int
		Event  api.Event
	}
	// streamDownMsg reports that the event stream ended.
	streamDownMsg struct {
		Stream int
		Err    error
	}
	// toastMsg shows a transient message.
	toastMsg struct {
		text string
		err  bool
	}
	// refreshMsg asks for a fresh snapshot.
	refreshMsg struct{}
)

// Update implements tea.Model.
//
// Every message passes the notification gate afterwards, so a queued
// notification pops up as soon as, and only once, no other modal is open.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := a.route(msg)
	if popup := a.drainPopups(); popup != nil {
		cmd = tea.Batch(cmd, popup)
	}

	return model, cmd
}

// route dispatches one message.
//
// It is deliberately a short router. Every branch delegates, which is what keeps this
// method readable as the number of message types grows.
func (a *App) route(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.resize(m)

		return a, nil
	case tea.KeyMsg:
		return a, a.handleKey(m)
	case tea.MouseMsg:
		return a, a.handleMouse(m)
	case snapshotMsg:
		return a, a.applySnapshot(m.Snapshot)
	case modelsMsg:
		return a, a.applyModels(m.Models)
	case wantBranchesMsg:
		return a, a.fetchBranches(m.Repo, m.Refresh)
	case branchesMsg:
		a.applyBranches(m)

		return a, nil
	case streamEventMsg:
		return a, a.handleStreamEvent(m)
	case streamDownMsg:
		return a, a.handleStreamDown(m)
	case reconnectMsg:
		return a, a.handleReconnect()
	case tickMsg:
		return a, a.handleTick()
	case toastMsg:
		a.toast = toast{text: m.text, err: m.err, until: time.Now().Add(toastLife)}

		return a, nil
	case refreshMsg:
		return a, a.fetchSnapshot()
	case featuresSavedMsg:
		if m.err != nil {
			message := m.err.Error()
			if strings.Contains(message, "flags were saved") {
				message += "; press F, select the saved flags, and save to retry"
			}
			return a, emit(toastMsg{text: message, err: true})
		}
		a.opts.Features = m.features
		a.board.nestedMissions = m.features.NestedMissions
		return a, tea.Batch(a.fetchSnapshot(), a.startStream(), emit(toastMsg{text: "Features saved"}))
	case modalDismissed:
		return a, nil
	}

	return a, a.handleIntent(msg)
}

// resize records the new terminal size.
func (a *App) resize(msg tea.WindowSizeMsg) {
	a.width, a.height = msg.Width, msg.Height

	// Reserve the header and footer rows.
	inner := msg.Height - 3

	a.board.SetSize(msg.Width, inner)
	a.operations.SetSize(msg.Width, inner)
	a.mrs.SetSize(msg.Width, inner)
	a.templates.SetSize(msg.Width, inner)
	a.notifications.SetSize(msg.Width, inner)
}

// handleKey routes a keypress: modals first, then globals, then the active view.
func (a *App) handleKey(msg tea.KeyMsg) tea.Cmd {
	// A modal owns the keyboard while it is up, so a stray key cannot act on the
	// board behind it.
	if a.modal != nil {
		next, cmd := a.modal.Update(msg)
		a.modal = next

		return cmd
	}

	if cmd, handled := a.handleGlobalKey(msg); handled {
		return cmd
	}

	switch a.active {
	case tabBoard:
		return a.board.Update(msg)
	case tabMRs:
		return a.mrs.Update(msg)
	case tabTemplates:
		return a.templates.Update(msg)
	case tabNotifications:
		return a.notifications.Update(msg)
	default:
		return a.operations.Update(msg)
	}
}

// handleMouse routes mouse events to tabs, modals, and the active view.
func (a *App) handleMouse(msg tea.MouseMsg) tea.Cmd {
	if a.modal != nil {
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			if _, ok := a.modal.(*helpModal); ok {
				a.modal = nil

				return emit(modalDismissed{})
			}
		}

		return nil
	}

	// Header click switches tabs. Each tab is its title plus one column of
	// padding either side, separated by a space, after the "q " prefix.
	if msg.Y == 0 && msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		start := 2

		for i, title := range a.tabTitles() {
			end := start + lipgloss.Width(title) + 2
			if msg.X >= start && msg.X < end {
				a.active = tab(i)

				return nil
			}

			start = end + 1
		}
	}

	if a.height < 3 {
		return nil
	}

	// Body area is between the header (2 rows) and footer (1 row).
	if msg.Y >= 2 && msg.Y < a.height-1 {
		bodyX := msg.X
		bodyY := msg.Y - 2

		switch a.active {
		case tabBoard:
			return a.board.HandleMouse(msg, bodyX, bodyY)
		case tabMRs:
			return a.mrs.HandleMouse(msg, bodyX, bodyY)
		case tabTemplates:
			return a.templates.HandleMouse(msg, bodyX, bodyY)
		case tabNotifications:
			return a.notifications.HandleMouse(msg, bodyX, bodyY)
		default:
			return a.operations.HandleMouse(msg, bodyX, bodyY)
		}
	}

	return nil
}

// handleGlobalKey handles the bindings that work everywhere.
func (a *App) handleGlobalKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	switch {
	case key.Matches(msg, a.keys.Quit):
		return tea.Quit, true
	case key.Matches(msg, a.keys.Features):
		a.modal = newFeaturesModal(a.opts.Features, a.opts.SaveFeatures, a.ctx())
		return nil, true
	case key.Matches(msg, a.keys.Help):
		a.modal = newHelp(a.helpBody())

		return nil, true
	case key.Matches(msg, a.keys.NextTab):
		a.active = (a.active + 1) % tabCount

		return nil, true
	case key.Matches(msg, a.keys.PrevTab):
		a.active = (a.active - 1 + tabCount) % tabCount

		return nil, true
	case key.Matches(msg, a.keys.Board):
		a.active = tabBoard

		return nil, true
	case key.Matches(msg, a.keys.Operations):
		a.active = tabOperations

		return nil, true
	case key.Matches(msg, a.keys.MRs):
		a.active = tabMRs

		return nil, true
	case key.Matches(msg, a.keys.Templates):
		a.active = tabTemplates

		return nil, true
	case key.Matches(msg, a.keys.Notices):
		a.active = tabNotifications

		return nil, true
	case key.Matches(msg, a.keys.Refresh):
		if a.active == tabMRs {
			return tea.Batch(a.fetchSnapshot(), a.refreshGitLab()), true
		}

		return a.fetchSnapshot(), true
	}

	return nil, false
}

// applySnapshot stores a fresh snapshot and hands it to the views.
func (a *App) applySnapshot(snap mission.Snapshot) tea.Cmd {
	a.snapshot = snap
	a.board.SetSnapshot(snap)
	a.operations.SetSnapshot(snap)

	return nil
}

// handleStreamEvent applies one event and re-arms the listener.
//
// Re-arming on every event is the standard way to model a channel as a bubbletea
// subscription: each received message schedules the next receive. Exactly one
// receive is outstanding at any moment, which is why every handler of a frame from
// the channel re-arms exactly once and nothing else ever does.
func (a *App) handleStreamEvent(msg streamEventMsg) tea.Cmd {
	cmds := []tea.Cmd{a.listen()}

	if msg.Stream != a.stream {
		return tea.Batch(cmds...)
	}

	a.lastEvent = time.Now()
	a.streamDown = false
	a.downSince = time.Time{}
	a.reconnectIn = 500 * time.Millisecond

	if cmd := a.applyEvent(msg.Event); cmd != nil {
		cmds = append(cmds, cmd)
	}

	return tea.Batch(cmds...)
}

// handleStreamDown records a dropped stream and schedules a reconnect with backoff.
//
// The daemon drops a subscriber that falls behind, so a disconnect is expected rather
// than exceptional; it is only worth telling the user about if it keeps happening,
// which the backoff makes visible in the header.
func (a *App) handleStreamDown(msg streamDownMsg) tea.Cmd {
	cmds := []tea.Cmd{a.listen()}

	// The stream this reports is one a reconnect already replaced, so its death is
	// old news and scheduling another attempt would double the retry rate.
	if msg.Stream != a.stream {
		return tea.Batch(cmds...)
	}

	a.streamDown = true

	if a.downSince.IsZero() {
		a.downSince = time.Now()
	}

	if msg.Err != nil {
		log := a.streamErr
		a.streamErr = msg.Err.Error()

		// Only surface a changed reason, so a flapping connection does not bury the
		// board in identical toasts.
		if log != a.streamErr {
			a.toast = toast{text: "event stream: " + a.streamErr, err: true, until: time.Now().Add(toastLife)}
		}
	}

	delay := a.reconnectIn
	if a.reconnectIn < 8*time.Second {
		a.reconnectIn *= 2
	}

	cmds = append(cmds, tea.Tick(delay, func(time.Time) tea.Msg { return reconnectMsg{} }))

	return tea.Batch(cmds...)
}

// reconnectMsg asks for another attempt at the event stream.
type reconnectMsg struct{}

// handleReconnect re-reads the daemon handle and opens a fresh stream.
//
// Re-reading is the point of the exercise. The daemon binds an ephemeral port and
// mints a new token every time it starts, so a board that retried only the address
// it was launched with would never reach a restarted daemon; it would sit on a
// frozen snapshot, showing every card in whatever lane it last heard about, for as
// long as it stayed open.
func (a *App) handleReconnect() tea.Cmd {
	var cmds []tea.Cmd

	switch moved, err := a.client.Refresh(); {
	case err != nil:
		// Nothing to do but keep trying: the daemon may be mid-restart, in which
		// case the handle is briefly absent.
		a.streamErr = err.Error()
	case moved:
		// A new daemon means new state, and the first frame of a stream is a
		// snapshot anyway; fetching one here means the board is right even if the
		// stream is refused. The model catalog is fetched for the same reason: a
		// different daemon may have been started with different agents.
		a.streamErr = ""
		cmds = append(cmds, a.fetchSnapshot(), a.fetchModels())
	}

	return tea.Batch(append(cmds, a.startStream())...)
}

// handleTick checks stream liveness and keeps relative timestamps honest.
func (a *App) handleTick() tea.Cmd {
	cmds := []tea.Cmd{tea.Tick(tickInterval, func(time.Time) tea.Msg { return tickMsg{} })}

	if a.toast.text != "" && time.Now().After(a.toast.until) {
		a.toast = toast{}
	}

	// The daemon heartbeats, so prolonged silence means the socket died quietly.
	// A half-open socket never errors, so nothing else would notice.
	if !a.streamDown && time.Since(a.lastEvent) > streamSilentAfter {
		a.streamDown = true
		a.downSince = time.Now()
		cmds = append(cmds, a.startStream(), a.fetchSnapshot())
	}

	return tea.Batch(cmds...)
}

// View implements tea.Model.
func (a *App) View() string {
	if a.width == 0 {
		return "starting…"
	}
	// The modal replaces the screen, so skip rendering the hidden board.
	if a.modal != nil {
		return a.modal.View(a.width, a.height)
	}

	var body string

	switch a.active {
	case tabOperations:
		body = a.operations.View()
	case tabMRs:
		body = a.mrs.View()
	case tabTemplates:
		body = a.templates.View()
	case tabNotifications:
		body = a.notifications.View()
	default:
		body = a.board.View()
	}

	screen := lipgloss.JoinVertical(lipgloss.Left, a.header(), body)

	return lipgloss.JoinVertical(lipgloss.Left, screen, a.footer())
}

// header renders the tab bar and status.
func (a *App) header() string {
	tabs := make([]string, 0, int(tabCount))

	for i, name := range a.tabTitles() {
		style := styles.TabInactive
		if tab(i) == a.active {
			style = styles.TabActive
		}

		tabs = append(tabs, style.Render(name))
	}

	left := styles.Title.Render("q ") + strings.Join(tabs, " ")

	host := a.snapshot.Self.Name
	if host == "" {
		host = string(a.snapshot.Self.ID)
	}
	if host == "" {
		host = "connecting…"
	}

	// Keep the tabs in place so their mouse targets do not move. Center the
	// local host when there is room, and use the spare header row for status
	// when it would collide with the badge.
	width := max(a.width, 1)
	leftWidth := lipgloss.Width(left)
	badgeWidth := min(lipgloss.Width(host)+2, max(width-leftWidth-1, 3))
	badge := styles.HostBadge.Render(ansi.Truncate(host, badgeWidth-2, "…"))
	start := max(leftWidth+1, (width-lipgloss.Width(badge))/2)
	line := left + strings.Repeat(" ", start-leftWidth) + badge
	status := a.status()
	second := ""
	if status != "" {
		room := width - lipgloss.Width(line) - 2
		if lipgloss.Width(status) <= room {
			line += strings.Repeat(" ", width-lipgloss.Width(line)-lipgloss.Width(status)) + status
		} else {
			second = ansi.Truncate(status, width, "…")
		}
	}
	// Extremely narrow terminals still keep the host visible on the second row.
	if lipgloss.Width(line) > width {
		line = ansi.Truncate(left, width, "…")
		second = styles.HostBadge.Render(ansi.Truncate(host, max(width-2, 0), "…"))
	}
	return lipgloss.JoinVertical(lipgloss.Left, line, ansi.Truncate(second, width, "…"))
}

// status renders the right-hand side of the header.
func (a *App) status() string {
	var parts []string

	if a.streamDown {
		parts = append(parts, styles.CardError.Render("● reconnecting"+a.downFor()))
	}

	if link := a.linkLabel(); link != "" {
		parts = append(parts, link)
	}

	if label := a.board.FilterLabel(); label != "" && a.active == tabBoard {
		parts = append(parts, styles.CardWaiting.Render(label+" (esc clears)"))
	}

	if label := a.mrs.FilterLabel(); label != "" && a.active == tabMRs {
		parts = append(parts, styles.CardWaiting.Render(label+" (esc clears)"))
	}

	if a.toast.text != "" {
		style := styles.Toast
		if a.toast.err {
			style = styles.ToastError
		}

		parts = append(parts, style.Render(a.toast.text))
	}

	return strings.Join(parts, "  ")
}

// linkLabel renders the pairing with another q, or nothing when there is none.
//
// A link that is up is drawn quietly and one that is down is drawn as an
// error, because the cards for missions on the other machine stop changing the
// moment it drops and look exactly as they did while it was up.
func (a *App) linkLabel() string {
	if a.remote.Role == mission.RoleStandalone {
		return ""
	}

	peer := "unpaired"
	if a.remote.Peer != nil {
		peer = a.remote.Peer.Name
		if peer == "" {
			peer = string(a.remote.Peer.ID)
		}
	}

	label := "⇄ " + peer

	if a.remote.Pending > 0 {
		label += fmt.Sprintf(" (%d pending)", a.remote.Pending)
	}

	// Standing by changes what this machine is doing, not just what it knows,
	// so it is said in place of how long the link has been down.
	if w := a.remote.Witness; w != nil && w.Standby {
		return styles.CardError.Render(label + " standing by")
	}

	if a.remote.Linked() {
		return styles.CardDetail.Render(label)
	}

	if a.remote.LastSyncAt.IsZero() {
		return styles.CardError.Render(label + " not connected")
	}

	return styles.CardError.Render(label + " offline " + shortDuration(time.Since(a.remote.LastSyncAt)))
}

// downFor renders how long the stream has been down, once that is long enough to
// mean something.
//
// A card's age is drawn from the snapshot, so a board that stopped receiving looks
// current: every relative timestamp on it keeps ticking. Saying how long the
// connection has been gone is what tells the human the lanes may be stale.
func (a *App) downFor() string {
	if a.downSince.IsZero() {
		return ""
	}

	down := time.Since(a.downSince)
	if down < streamSilentAfter {
		return ""
	}

	return " " + shortDuration(down)
}

// footer renders the contextual help line.
func (a *App) footer() string {
	var bindings []key.Binding

	switch a.active {
	case tabBoard:
		bindings = a.board.Help()
	case tabMRs:
		bindings = a.mrs.Help()
	case tabTemplates:
		bindings = a.templates.Help()
	case tabNotifications:
		bindings = a.notifications.Help()
	default:
		bindings = a.operations.Help()
	}

	bindings = append(bindings, a.keys.NextTab, a.keys.Help, a.keys.Quit)

	parts := make([]string, 0, len(bindings))

	for _, binding := range bindings {
		help := binding.Help()
		if help.Key == "" {
			continue
		}

		parts = append(parts, help.Key+" "+help.Desc)
	}

	return styles.Footer.Render(styles.Truncate(strings.Join(parts, "   "), a.width))
}

// helpBody renders the full keymap for the help overlay.
func (a *App) helpBody() string {
	sections := []struct {
		name   string
		groups [][]key.Binding
	}{
		{"global", keys.NewGlobal().FullHelp()},
		{"board", a.board.FullHelp()},
		{"operations", keys.NewOperations().FullHelp()},
		{"merge requests", keys.NewMRs().FullHelp()},
		{"templates", keys.NewTemplates().FullHelp()},
		{"notifications", keys.NewNotifications().FullHelp()},
		{"forms", keys.NewForm().FullHelp()},
	}

	var rows []string

	for _, section := range sections {
		rows = append(rows, styles.FieldLabelFocused.Render(section.name))

		for _, group := range section.groups {
			var line []string

			for _, binding := range group {
				help := binding.Help()
				if help.Key == "" {
					continue
				}

				// A fixed-width cell per binding, so the columns line up down the
				// overlay rather than drifting with each description's length.
				line = append(line, fmt.Sprintf("%-11s %-*s", help.Key, helpDescWidth, help.Desc))
			}

			if len(line) > 0 {
				rows = append(rows, "  "+strings.TrimRight(strings.Join(line, " "), " "))
			}
		}

		rows = append(rows, "")
	}

	rows = append(rows,
		styles.CardDetail.Render("ctrl+h/j/k/l are deliberately unbound: your tmux config"),
		styles.CardDetail.Render("routes them to vim-tmux-navigator, so they never arrive."),
	)

	return strings.Join(rows, "\n")
}

// tabTitles lists the tab labels in tab order.
func (a *App) tabTitles() []string {
	return []string{a.board.Title(), a.operations.Title(), a.mrs.Title(), a.templates.Title(), a.notifications.Title()}
}

// currentOperationID returns the operation to preselect in a new-mission form.
func (a *App) currentOperationID() mission.OperationID {
	if a.active == tabOperations {
		if operation, ok := a.operations.Selected(); ok {
			return operation.ID
		}
	}

	if ms, ok := a.board.Selected(); ok {
		return ms.OperationID
	}

	if len(a.snapshot.Operations) > 0 {
		return a.snapshot.Operations[0].ID
	}

	return ""
}

// ctx is the context used for daemon calls.
//
// Requests are short-lived and the client applies its own timeout, so a background
// context is the right scope here.
func (a *App) ctx() context.Context { return context.Background() }

// applyBranches hands a repo's branches to whichever branch modal is open.
//
// The picker and the list behind it both hold a copy, so an answer that arrives
// while the user is already typing lands in the box in front of them as well as
// in the one they will come back to.
func (a *App) applyBranches(msg branchesMsg) {
	switch open := a.modal.(type) {
	case *branchModal:
		open.setBranches(msg.Repo, msg.Branches)
	case *branchPicker:
		open.parent.setBranches(msg.Repo, msg.Branches)

		if open.repo.Name == msg.Repo {
			open.setBranches(msg.Branches)
		}
	}
}

// applyModels records the catalog and hands it to an open mission form.
//
// A form already on screen is updated in place rather than left with whatever
// was known when it opened, which is what makes the fetch issued on opening it
// worth making at all.
func (a *App) applyModels(models map[mission.Tool]mission.ModelSet) tea.Cmd {
	if len(models) == 0 {
		return nil
	}

	a.opts.Models = models

	switch form := a.modal.(type) {
	case *missionForm:
		form.setModels(models)
	case *templateForm:
		form.setModels(models)
	}

	return nil
}
