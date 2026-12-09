package tui

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/tui/keys"
	"github.com/justinrush/q/internal/tui/styles"
)

// mrCardHeight is four body lines, two border lines, and the instance stripe.
const mrCardHeight = 4 + 2 + 1

// collapsedMRLaneWidth is the width of a lane folded away with z: enough for
// its count and a few letters of its label.
const collapsedMRLaneWidth = 6

// MRBoard is the merge request kanban.
//
// It only shows what the daemon reports: the lanes are decided by
// gitlab.Classify on every refresh, so cards move on their own and there is
// nothing to drag.
type MRBoard struct {
	keys keys.MRs

	state  api.GitLabState
	lanes  [][]gitlab.MR
	width  int
	height int

	lane   int
	cursor []int
	scroll []int
	// collapsed marks the lanes folded down to a narrow strip, so the others
	// get their width.
	collapsed []bool
	// selected is the key of the selected MR, so a refresh that reorders a lane
	// keeps the cursor on the same card.
	selected string
	// loaded is set once any state has arrived, so an empty board can tell
	// "nothing configured" from "not heard yet".
	loaded bool

	// filter limits the board to one project, empty for all.
	filter string
	// colors is each project's stripe color. An entry is kept once given so a
	// repo never changes color while the board is open.
	colors map[string]int

	lastClickTime time.Time
	lastClickLane int
	lastClickIdx  int
}

// The messages the MR board emits.
type (
	openMRMsg         struct{ MR gitlab.MR }
	mrMissionMsg      struct{ MR gitlab.MR }
	closeMRMsg        struct{ MR gitlab.MR }
	draftMRMsg        struct{ MR gitlab.MR }
	addGitLabMsg      struct{}
	refreshGitLabMsg  struct{}
	gitlabStatsMsg    struct{}
	mrFilterPromptMsg struct{}
	// setMRFilterMsg limits the MR board to one project, or clears the filter.
	setMRFilterMsg struct{ Project string }
	// gitlabStateMsg carries a fetched or pushed MR board.
	gitlabStateMsg struct{ State api.GitLabState }
)

// NewMRBoard returns an empty MR board.
func NewMRBoard() *MRBoard {
	return &MRBoard{
		keys:          keys.NewMRs(),
		lanes:         make([][]gitlab.MR, len(gitlab.Lanes)),
		cursor:        make([]int, len(gitlab.Lanes)),
		scroll:        make([]int, len(gitlab.Lanes)),
		collapsed:     make([]bool, len(gitlab.Lanes)),
		colors:        map[string]int{},
		lastClickLane: -1,
		lastClickIdx:  -1,
	}
}

// mrActions maps keys to handlers.
var mrActions = map[string]func(*MRBoard) tea.Cmd{
	keyLeft:     (*MRBoard).focusPrevLane,
	keyVimLeft:  (*MRBoard).focusPrevLane,
	keyRight:    (*MRBoard).focusNextLane,
	keyVimRight: (*MRBoard).focusNextLane,
	keyUp:       (*MRBoard).selectPrev,
	keyVimUp:    (*MRBoard).selectPrev,
	keyDown:     (*MRBoard).selectNext,
	keyVimDown:  (*MRBoard).selectNext,
	"g":         (*MRBoard).selectFirst,
	"G":         (*MRBoard).selectLast,
	"o":         (*MRBoard).open,
	keyEnter:    (*MRBoard).open,
	"n":         (*MRBoard).newMission,
	"c":         (*MRBoard).closeMR,
	"d":         (*MRBoard).draftMR,
	"a":         func(*MRBoard) tea.Cmd { return emit(addGitLabMsg{}) },
	"r":         func(*MRBoard) tea.Cmd { return emit(refreshGitLabMsg{}) },
	"i":         func(*MRBoard) tea.Cmd { return emit(gitlabStatsMsg{}) },
	"z":         (*MRBoard).toggleCollapse,
	"/":         func(*MRBoard) tea.Cmd { return emit(mrFilterPromptMsg{}) },
	keyEsc:      (*MRBoard).clearFilter,
}

// Title is the tab label.
func (m *MRBoard) Title() string { return "MRs" }

// Help returns the view's bindings.
func (m *MRBoard) Help() []key.Binding { return m.keys.ShortHelp() }

// FullHelp returns every binding, grouped.
func (m *MRBoard) FullHelp() [][]key.Binding { return m.keys.FullHelp() }

// SetSize records the space the view may use.
func (m *MRBoard) SetSize(width, height int) {
	m.width, m.height = width, height
	m.ensureVisible()
}

// State returns what the board is showing.
func (m *MRBoard) State() api.GitLabState { return m.state }

// SetState replaces the board's contents, keeping the selection on the same MR
// when it is still in the focused lane.
func (m *MRBoard) SetState(state api.GitLabState) {
	m.state = state
	m.loaded = true
	m.assignColors()
	m.rebuild()
}

// SetFilter limits the board to one project; "" shows every project.
func (m *MRBoard) SetFilter(project string) {
	m.filter = project
	m.rebuild()
}

func (m *MRBoard) clearFilter() tea.Cmd {
	if m.filter != "" {
		m.SetFilter("")
	}

	return nil
}

// FilterLabel describes the active project filter, empty when none is set.
func (m *MRBoard) FilterLabel() string {
	if m.filter == "" {
		return ""
	}

	return "filter: " + m.filter
}

// Projects lists the projects with an MR on the board, sorted, with how many
// MRs each has.
func (m *MRBoard) Projects() ([]string, map[string]int) {
	counts := map[string]int{}

	for _, mr := range m.state.MRs {
		counts[mr.Project]++
	}

	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}

	sort.Strings(names)

	return names, counts
}

// ProjectColor is the stripe color of a project.
func (m *MRBoard) ProjectColor(project string) int {
	if idx, ok := m.colors[project]; ok {
		return idx
	}

	return projectHash(project)
}

// assignColors gives every project on the board a color. A project's hash
// picks its color so it usually keeps it across restarts; when that color is
// taken and a free one remains, the next free one is used instead, so a few
// repos never share a stripe.
func (m *MRBoard) assignColors() {
	names, _ := m.Projects()
	used := map[int]bool{}

	for _, idx := range m.colors {
		used[idx] = true
	}

	n := len(styles.Palette)

	for _, name := range names {
		if _, ok := m.colors[name]; ok {
			continue
		}

		idx := projectHash(name)
		for probe := 0; probe < n && used[idx]; probe++ {
			idx = (idx + 1) % n
		}

		m.colors[name] = idx
		used[idx] = true
	}
}

func projectHash(project string) int {
	if len(styles.Palette) == 0 {
		return 0
	}

	h := fnv.New32a()
	_, _ = h.Write([]byte(project))

	return int(h.Sum32()) % len(styles.Palette)
}

// rebuild sorts the state's MRs into lanes, newest change first.
func (m *MRBoard) rebuild() {
	for i := range m.lanes {
		m.lanes[i] = m.lanes[i][:0]
	}

	index := map[gitlab.Lane]int{}
	for i, lane := range gitlab.Lanes {
		index[lane] = i
	}

	for _, mr := range m.state.MRs {
		if m.filter != "" && mr.Project != m.filter {
			continue
		}

		if i, ok := index[mr.Lane]; ok {
			m.lanes[i] = append(m.lanes[i], mr)
		}
	}

	for _, lane := range m.lanes {
		sort.SliceStable(lane, func(i, j int) bool {
			return lane[i].UpdatedAt.After(lane[j].UpdatedAt)
		})
	}

	if m.selected != "" {
		for i, mr := range m.lanes[m.lane] {
			if mr.Key() == m.selected {
				m.cursor[m.lane] = i
			}
		}
	}

	m.clamp()
}

// Update handles a keypress.
func (m *MRBoard) Update(msg tea.KeyMsg) tea.Cmd {
	if handler, ok := mrActions[msg.String()]; ok {
		return handler(m)
	}

	return nil
}

// HandleMouse selects a card on click and scrolls on the wheel.
func (m *MRBoard) HandleMouse(msg tea.MouseMsg, x, y int) tea.Cmd {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return m.selectPrev()
	case tea.MouseButtonWheelDown:
		return m.selectNext()
	case tea.MouseButtonLeft:
	default:
		return nil
	}

	if msg.Action != tea.MouseActionPress {
		return nil
	}

	lane := m.lane
	if !m.focusMode() {
		widths := m.laneWidths()
		edge := 0
		lane = -1

		for i, w := range widths {
			if x >= edge && x < edge+w {
				lane = i

				break
			}

			edge += w + laneGap
		}

		if lane < 0 {
			return nil
		}
	}

	// One status line, then the lane header.
	row := y - 2
	if row < 0 {
		m.lane = lane

		return nil
	}

	if m.laneCollapsed(lane) {
		m.lane = lane

		return nil
	}

	idx := m.scroll[lane] + row/mrCardHeight
	if idx < len(m.lanes[lane]) {
		m.lane = lane
		m.cursor[lane] = idx
		m.remember()

		return m.registerClick(lane, idx)
	}

	return nil
}

// registerClick records a card click and opens the MR on a double-click.
func (m *MRBoard) registerClick(lane, idx int) tea.Cmd {
	now := time.Now()
	if !m.lastClickTime.IsZero() && now.Sub(m.lastClickTime) < 400*time.Millisecond &&
		m.lastClickLane == lane && m.lastClickIdx == idx {
		m.lastClickTime, m.lastClickLane, m.lastClickIdx = time.Time{}, -1, -1

		return m.open()
	}

	m.lastClickTime, m.lastClickLane, m.lastClickIdx = now, lane, idx

	return nil
}

// Selected returns the selected MR. A collapsed lane has none, so no action
// lands on a card that cannot be seen.
func (m *MRBoard) Selected() (gitlab.MR, bool) {
	cards := m.lanes[m.lane]
	if len(cards) == 0 || m.laneCollapsed(m.lane) {
		return gitlab.MR{}, false
	}

	return cards[clamp(m.cursor[m.lane], len(cards)-1)], true
}

func (m *MRBoard) remember() {
	if mr, ok := m.Selected(); ok {
		m.selected = mr.Key()
	}
}

func (m *MRBoard) clamp() {
	for i := range m.lanes {
		m.cursor[i] = clamp(m.cursor[i], max(len(m.lanes[i])-1, 0))
	}

	m.remember()
	m.ensureVisible()
}

func (m *MRBoard) visibleCards() int {
	return max((m.height-3)/mrCardHeight, 1)
}

func (m *MRBoard) ensureVisible() {
	if m.cursor == nil {
		return
	}

	visible := m.visibleCards()

	for i := range m.lanes {
		switch {
		case m.cursor[i] < m.scroll[i]:
			m.scroll[i] = m.cursor[i]
		case m.cursor[i] >= m.scroll[i]+visible:
			m.scroll[i] = m.cursor[i] - visible + 1
		}
	}
}

// toggleCollapse folds the focused lane to a narrow strip, or opens it again.
func (m *MRBoard) toggleCollapse() tea.Cmd {
	m.collapsed[m.lane] = !m.collapsed[m.lane]

	return nil
}

// laneCollapsed reports that a lane is drawn folded. Focus mode shows one lane
// at a time, so there it always shows the cards.
func (m *MRBoard) laneCollapsed(lane int) bool {
	return m.collapsed[lane] && !m.focusMode()
}

func (m *MRBoard) focusPrevLane() tea.Cmd {
	m.lane = (m.lane - 1 + len(gitlab.Lanes)) % len(gitlab.Lanes)
	m.remember()

	return nil
}

func (m *MRBoard) focusNextLane() tea.Cmd {
	m.lane = (m.lane + 1) % len(gitlab.Lanes)
	m.remember()

	return nil
}

func (m *MRBoard) selectPrev() tea.Cmd {
	if m.cursor[m.lane] > 0 {
		m.cursor[m.lane]--
	}

	m.clamp()

	return nil
}

func (m *MRBoard) selectNext() tea.Cmd {
	m.cursor[m.lane]++
	m.clamp()

	return nil
}

func (m *MRBoard) selectFirst() tea.Cmd {
	m.cursor[m.lane] = 0
	m.clamp()

	return nil
}

func (m *MRBoard) selectLast() tea.Cmd {
	m.cursor[m.lane] = len(m.lanes[m.lane]) - 1
	m.clamp()

	return nil
}

// withSelected emits the message make builds for the selected MR, if any.
func (m *MRBoard) withSelected(build func(gitlab.MR) tea.Msg) tea.Cmd {
	mr, ok := m.Selected()
	if !ok {
		return nil
	}

	return emit(build(mr))
}

func (m *MRBoard) open() tea.Cmd {
	return m.withSelected(func(mr gitlab.MR) tea.Msg { return openMRMsg{MR: mr} })
}

func (m *MRBoard) newMission() tea.Cmd {
	return m.withSelected(func(mr gitlab.MR) tea.Msg { return mrMissionMsg{MR: mr} })
}

func (m *MRBoard) closeMR() tea.Cmd {
	return m.withSelected(func(mr gitlab.MR) tea.Msg { return closeMRMsg{MR: mr} })
}

func (m *MRBoard) draftMR() tea.Cmd {
	return m.withSelected(func(mr gitlab.MR) tea.Msg { return draftMRMsg{MR: mr} })
}

// focusMode reports that the terminal is too narrow for five columns.
func (m *MRBoard) focusMode() bool { return m.width < focusModeBelow }

// laneWidths gives each collapsed lane a narrow strip and shares the rest
// evenly between the open lanes.
func (m *MRBoard) laneWidths() []int {
	n := len(gitlab.Lanes)
	available := m.width - (n-1)*laneGap
	open := n

	for i := range n {
		if m.laneCollapsed(i) {
			available -= collapsedMRLaneWidth
			open--
		}
	}

	each, remainder := 0, 0
	if open > 0 {
		each = max(available/open, MinCardWidth)
		remainder = max(available-each*open, 0)
	}

	widths := make([]int, n)
	for i := range widths {
		if m.laneCollapsed(i) {
			widths[i] = collapsedMRLaneWidth

			continue
		}

		widths[i] = each

		if remainder > 0 {
			widths[i]++
			remainder--
		}
	}

	return widths
}

var mrLaneLabels = map[gitlab.Lane]string{
	gitlab.LaneDraft:      "DEV: Draft",
	gitlab.LaneWaiting:    "DEV: Waiting",
	gitlab.LaneRespond:    "DEV: Waiting on me",
	gitlab.LanePQAWaiting: "PQA: Waiting on me",
	gitlab.LanePQADone:    "PQA: Waiting on Dev",
}

// View renders the board.
func (m *MRBoard) View() string {
	status := m.statusLine()

	if len(m.state.Instances) == 0 {
		hint := "No GitLab instance is configured. Press a to add one."
		if !m.loaded {
			hint = "Loading merge requests…"
		}

		return lipgloss.JoinVertical(lipgloss.Left, status, "", styles.CardDetail.Render("  "+hint))
	}

	if m.focusMode() {
		header := fmt.Sprintf("‹ %d/%d %s %d ›", m.lane+1, len(gitlab.Lanes),
			mrLaneLabels[gitlab.Lanes[m.lane]], len(m.lanes[m.lane]))

		return lipgloss.JoinVertical(lipgloss.Left, status,
			styles.LaneHeaderFocused.Render(styles.Truncate(header, m.width)),
			m.renderCards(m.lane, max(m.width, MinCardWidth)))
	}

	widths := m.laneWidths()
	columns := make([]string, 0, len(widths))

	for i, w := range widths {
		columns = append(columns, m.renderLane(i, w))
	}

	return lipgloss.JoinVertical(lipgloss.Left, status,
		lipgloss.JoinHorizontal(lipgloss.Top, spaceColumns(columns)...))
}

func (m *MRBoard) renderLane(lane, width int) string {
	style := styles.LaneHeader
	if lane == m.lane {
		style = styles.LaneHeaderFocused
	}

	if m.laneCollapsed(lane) {
		return lipgloss.NewStyle().Width(width).Render(lipgloss.JoinVertical(lipgloss.Left,
			style.Render(styles.Truncate(fmt.Sprintf("▸%d", len(m.lanes[lane])), width)),
			m.renderCollapsedLabel(lane, width)))
	}

	label := fmt.Sprintf("%s %d", mrLaneLabels[gitlab.Lanes[lane]], len(m.lanes[lane]))

	return lipgloss.NewStyle().Width(width).Render(lipgloss.JoinVertical(lipgloss.Left,
		style.Render(styles.Truncate(label, width)), m.renderCards(lane, width)))
}

// renderCollapsedLabel writes a folded lane's label one word per line.
func (m *MRBoard) renderCollapsedLabel(lane, width int) string {
	words := strings.Fields(mrLaneLabels[gitlab.Lanes[lane]])
	lines := make([]string, 0, len(words))

	for _, w := range words {
		lines = append(lines, styles.CardDetail.Render(styles.Truncate(w, width)))
	}

	return strings.Join(lines, "\n")
}

func (m *MRBoard) renderCards(lane, width int) string {
	cards := m.lanes[lane]
	if len(cards) == 0 {
		return styles.CardDetail.Render(styles.Truncate(" —", width))
	}

	start := clamp(m.scroll[lane], len(cards)-1)
	end := min(len(cards), start+m.visibleCards())

	out := make([]string, 0, end-start+1)
	for i := start; i < end; i++ {
		out = append(out, m.renderCard(cards[i], width, lane == m.lane && i == m.cursor[lane]))
	}

	if end < len(cards) {
		out = append(out, styles.Footer.Render(styles.Truncate(fmt.Sprintf(" +%d below", len(cards)-end), width)))
	}

	return strings.Join(out, "\n")
}

func (m *MRBoard) renderCard(mr gitlab.MR, width int, selected bool) string {
	width = max(width, MinCardWidth)
	frame := width - cardBorderWidth
	content := frame - cardPaddingWidth

	title := mr.Title
	if glyph := pipelineGlyph(mr.Pipeline); glyph != "" {
		title = glyph + " " + title
	}

	ref := fmt.Sprintf("!%d %s", mr.IID, mr.Project)

	body := strings.Join([]string{
		styles.CardTitle.Render(styles.Truncate(title, content)),
		styles.CardDetail.Render(styles.Truncate(ref, content)),
		m.peopleLine(mr, content),
		styles.CardDetail.Render(styles.Truncate(mrMeta(mr, time.Now()), content)),
	}, "\n")

	style := styles.Card
	if selected {
		style = styles.CardSelected
	}

	return lipgloss.JoinVertical(lipgloss.Left,
		style.Width(frame).Render(body),
		styles.Stripe(m.ProjectColor(mr.Project), width, mr.Instance+" · "+mr.SourceBranch))
}

// peopleLine shows who the MR is waiting on: the reviewers on MRs I develop,
// the author on ones I review.
func (m *MRBoard) peopleLine(mr gitlab.MR, width int) string {
	if mr.Lane == gitlab.LanePQAWaiting || mr.Lane == gitlab.LanePQADone {
		return styles.CardDetail.Render(styles.Truncate("by "+mr.Author, width))
	}

	if len(mr.Reviewers) == 0 {
		return styles.CardWaiting.Render(styles.Truncate("no reviewer", width))
	}

	parts := make([]string, 0, len(mr.Reviewers))
	for _, r := range mr.Reviewers {
		parts = append(parts, reviewerGlyph(mr, r)+r.Username)
	}

	return styles.CardDetail.Render(styles.Truncate(strings.Join(parts, " "), width))
}

// reviewerGlyph marks where a reviewer stands.
func reviewerGlyph(mr gitlab.MR, r gitlab.Reviewer) string {
	switch {
	case mr.ApprovedByUser(r.Username):
		return "✓"
	case r.State == gitlab.ReviewRequestedChanges:
		return "✎"
	case r.State == gitlab.ReviewReviewed:
		return "◉"
	default:
		return "·"
	}
}

// pipelineGlyph marks the head pipeline's status.
func pipelineGlyph(status string) string {
	switch status {
	case "success":
		return "✓"
	case "failed":
		return "✕"
	case "running", "pending", "created", "preparing", "waiting_for_resource":
		return "◐"
	case "canceled", "skipped", "manual":
		return "○"
	default:
		return ""
	}
}

// mrMeta is the open-thread count and how long ago the MR changed.
func mrMeta(mr gitlab.MR, now time.Time) string {
	parts := []string{}

	if n := mr.OpenThreads(); n > 0 {
		noun := "threads"
		if n == 1 {
			noun = "thread"
		}

		parts = append(parts, fmt.Sprintf("%d open %s", n, noun))
	}

	if !mr.UpdatedAt.IsZero() {
		parts = append(parts, "updated "+shortDuration(now.Sub(mr.UpdatedAt))+" ago")
	}

	return strings.Join(parts, " · ")
}

// statusLine summarizes each instance's polling.
func (m *MRBoard) statusLine() string {
	parts := make([]string, 0, len(m.state.Instances))

	for _, inst := range m.state.Instances {
		parts = append(parts, instanceStatus(inst, time.Now()))
	}

	return styles.Truncate(" "+strings.Join(parts, "   "), m.width)
}

// instanceStatus renders one instance's polling state.
func instanceStatus(inst api.GitLabInstanceStatus, now time.Time) string {
	st := inst.Stats
	text := inst.Name + " every " + shortDuration(inst.Refresh)

	switch {
	case inst.Refreshing:
		text += " · refreshing…"
	case st.Runs == 0:
		text += " · not yet refreshed"
	default:
		text += fmt.Sprintf(" · %s (p95 %s) · %s ago", roundDuration(st.LastDuration), roundDuration(st.P95),
			shortDuration(now.Sub(st.LastStart.Add(st.LastDuration))))
	}

	if st.LastError != "" {
		return styles.CardError.Render(text + " · " + st.LastError)
	}

	return styles.CardDetail.Render(text)
}

// roundDuration renders a refresh duration to a readable precision.
func roundDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return "0s"
	case d < time.Second:
		return d.Round(10 * time.Millisecond).String()
	default:
		return d.Round(100 * time.Millisecond).String()
	}
}
