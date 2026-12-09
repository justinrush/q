package tui

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/paths"
	"github.com/justinrush/q/internal/tui/keys"
	"github.com/justinrush/q/internal/usage"
	"github.com/muesli/termenv"
)

// Render tests compare plain text, so color is switched off globally.
//
// lipgloss keeps its color profile in a package-level variable, which is why none of
// these tests may run in parallel.
func init() { lipgloss.SetColorProfile(termenv.Ascii) }

// testOperation returns an operation with a known palette slot.
func testOperation(id, name string, colorIdx int) mission.Operation {
	return mission.Operation{ID: mission.OperationID(id), Name: name, Slug: mission.Slug(name), ColorIdx: colorIdx}
}

// testMission returns a mission in a lane.
func testMission(id, name string, operationID mission.OperationID, status mission.Status) mission.Mission {
	return mission.Mission{
		ID:          mission.MissionID(id),
		OperationID: operationID,
		Name:        name,
		Slug:        mission.Slug(name),
		Tool:        mission.ToolClaude,
		Status:      status,
		AgentState:  mission.AgentUnknown,
		Prompt:      "do the thing",
	}
}

// The stripe is how a glance at the board tells you which investigation a card belongs
// to, so it has to carry the operation's name and span the card's full width.
func TestRenderCardShowsTheOperationStripe(t *testing.T) {
	ms := testMission("ms_1", "add endpoint", "op_1", mission.StatusDebrief)
	operation := testOperation("op_1", "Discussions API", 0)

	const width = 40

	out := renderCard(ms, operation, "", width, false)
	lines := strings.Split(out, "\n")

	stripe := lines[len(lines)-1]
	if !strings.Contains(stripe, "Discussions API") {
		t.Errorf("last line should be the operation stripe, got %q", stripe)
	}

	for i, line := range lines {
		if got := lipgloss.Width(line); got != width {
			t.Errorf("line %d width = %d, want %d: %q", i, got, width, line)
		}
	}
}

func TestRenderCardIncludesToolAndPlanMode(t *testing.T) {
	ms := testMission("ms_1", "add endpoint", "op_1", mission.StatusBriefing)
	ms.PlanMode = true

	out := renderCard(ms, testOperation("op_1", "T", 0), "", 44, false)

	for _, want := range []string{"add endpoint", "claude", "plan"} {
		if !strings.Contains(out, want) {
			t.Errorf("card should mention %q:\n%s", want, out)
		}
	}
}

// A blocked agent and a failed launch are the two things needing a human, so they take
// the detail line ahead of the agent's closing message.
func TestRenderCardPrioritisesWhatNeedsAttention(t *testing.T) {
	base := testMission("ms_1", "mission", "op_1", mission.StatusAwaiting)
	base.LastMessage = "finished the refactor"

	waiting := base
	waiting.WaitingFor = "Bash(rm -rf build)"

	out := renderCard(waiting, testOperation("op_1", "T", 0), "", 46, false)
	if !strings.Contains(out, "rm -rf build") {
		t.Errorf("a blocked agent should be shown:\n%s", out)
	}

	if strings.Contains(out, "finished the refactor") {
		t.Errorf("the closing message should yield to the block:\n%s", out)
	}

	failed := base
	failed.LaunchError = "fetching origin/main failed"

	out = renderCard(failed, testOperation("op_1", "T", 0), "", 46, false)
	if !strings.Contains(out, "launch failed") {
		t.Errorf("a failed launch should be shown:\n%s", out)
	}
}

func TestRenderCardShowsBadges(t *testing.T) {
	ms := testMission("ms_1", "mission", "op_1", mission.StatusActive)
	ms.Badges = []mission.Badge{{Kind: mission.BadgeAPIError, Detail: "rate_limit"}}

	out := renderCard(ms, testOperation("op_1", "T", 0), "", 50, false)
	if !strings.Contains(out, "api:rate_limit") {
		t.Errorf("badge missing:\n%s", out)
	}
}

// A card must stay inside its column however long the content is, or it would bleed
// into the neighbouring lane.
func TestRenderCardNeverExceedsItsWidth(t *testing.T) {
	ms := testMission("ms_1", strings.Repeat("very-long-name ", 12), "op_1", mission.StatusDebrief)
	ms.WaitingFor = strings.Repeat("blocked ", 20)

	for _, width := range []int{20, 24, 32, 48, 80} {
		out := renderCard(ms, testOperation("op_1", strings.Repeat("Operation ", 10), 3), "", width, false)

		for i, line := range strings.Split(out, "\n") {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("width %d: line %d is %d wide: %q", width, i, got, line)
			}
		}
	}
}

func TestRenderCardHonoursMinimumWidth(t *testing.T) {
	out := renderCard(testMission("ms_1", "t", "op_1", mission.StatusBriefing), testOperation("op_1", "T", 0), "", 4, false)

	for _, line := range strings.Split(out, "\n") {
		if got := lipgloss.Width(line); got != MinCardWidth {
			t.Errorf("line width = %d, want the minimum %d: %q", got, MinCardWidth, line)
		}
	}
}

// Below the threshold, five columns would each be an unreadable sliver, so the board
// shows one lane properly instead.
func TestLayoutSwitchesToFocusModeWhenNarrow(t *testing.T) {
	narrow := computeLayout(focusModeBelow-1, 40, false, 2, false)
	if !narrow.Focus {
		t.Error("a narrow terminal should use focus mode")
	}

	if narrow.Widths[2] == 0 {
		t.Error("the focused lane should get the width")
	}

	wide := computeLayout(200, 40, false, 0, false)
	if wide.Focus {
		t.Error("a wide terminal should show all lanes")
	}
}

// Collapsing done frees its share for the lanes describing work still in flight.
func TestLayoutCollapsesDoneByDefault(t *testing.T) {
	collapsed := computeLayout(200, 40, false, 0, false)

	doneIdx := len(mission.Lanes) - 1
	if collapsed.Widths[doneIdx] != collapsedDoneWidth {
		t.Errorf("done width = %d, want %d", collapsed.Widths[doneIdx], collapsedDoneWidth)
	}

	expanded := computeLayout(200, 40, true, 0, false)
	if expanded.Widths[doneIdx] <= collapsedDoneWidth {
		t.Errorf("expanded done width = %d, want more than %d",
			expanded.Widths[doneIdx], collapsedDoneWidth)
	}

	// Expanding done must take room from the other lanes, not from nowhere.
	if expanded.Widths[0] >= collapsed.Widths[0] {
		t.Errorf("other lanes should shrink when done expands: %d then %d",
			collapsed.Widths[0], expanded.Widths[0])
	}
}

// The lanes must fill the terminal without overflowing it, or the rightmost column
// wraps and the grid breaks.
func TestLayoutFitsTheTerminal(t *testing.T) {
	for _, width := range []int{110, 137, 160, 200, 240} {
		for _, expanded := range []bool{false, true} {
			layout := computeLayout(width, 40, expanded, 0, false)

			total := (len(mission.Lanes) - 1) * laneGap
			for _, w := range layout.Widths {
				total += w
			}

			if total > width {
				t.Errorf("width %d expanded=%v: lanes total %d", width, expanded, total)
			}
		}
	}
}

func TestLayoutAlwaysShowsAtLeastOneCard(t *testing.T) {
	for _, height := range []int{1, 4, 6, 10, 40} {
		if got := computeLayout(200, height, false, 0, false).VisibleCards; got < 1 {
			t.Errorf("height %d: VisibleCards = %d, want at least 1", height, got)
		}
	}
}

// boardWith returns a board holding the given missions.
func boardWith(operations []mission.Operation, missions []mission.Mission) *Board {
	board := NewBoard()
	board.SetSize(200, 40)
	board.SetSnapshot(mission.Snapshot{Operations: operations, Missions: missions})

	return board
}

// keyMsg builds the key message bubbletea would deliver for a printable key.
func keyMsg(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// The board must not act on a card when its lane is empty.
func TestBoardActionsAreNoopsOnAnEmptyLane(t *testing.T) {
	board := boardWith(nil, nil)

	for _, action := range []func(*Board) tea.Cmd{
		(*Board).openDebrief, (*Board).editMission, (*Board).deleteMission,
		(*Board).togglePlan, (*Board).toggleQueued, (*Board).takeMission, (*Board).messageAgent,
		(*Board).moveCardRight,
	} {
		if cmd := action(board); cmd != nil {
			if msg := cmd(); msg != nil {
				t.Errorf("an empty lane produced %T", msg)
			}
		}
	}
}

// A mission in briefing has no session to debrief, so enter opens its editor instead of failing.
func TestOpenDebriefOnADraftOpensTheEditor(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "T", 0)}
	board := boardWith(operations, []mission.Mission{testMission("ms_1", "draft mission", "op_1", mission.StatusBriefing)})

	cmd := board.openDebrief()
	if cmd == nil {
		t.Fatal("expected a command")
	}

	if _, ok := cmd().(editMissionMsg); !ok {
		t.Errorf("got %T, want editMissionMsg", cmd())
	}
}

func TestOpenDebriefOnALaunchedMissionOpensTheDebrief(t *testing.T) {
	started := time.Now()

	ms := testMission("ms_1", "running", "op_1", mission.StatusDebrief)
	ms.StartedAt = &started

	board := boardWith([]mission.Operation{testOperation("op_1", "T", 0)}, []mission.Mission{ms})
	board.lane = 3

	cmd := board.openDebrief()
	if cmd == nil {
		t.Fatal("expected a command")
	}

	if _, ok := cmd().(openDebriefMsg); !ok {
		t.Errorf("got %T, want openDebriefMsg", cmd())
	}
}

// Moving a launched card back into progress resumes an agent, which needs a message
// first, so it asks rather than acting.
func TestMovingALaunchedCardIntoProgressAsksFirst(t *testing.T) {
	started := time.Now()

	// Lanes run briefing, active, awaiting, debrief, closed, so the card has to start
	// in awaiting for one step left to land on active.
	ms := testMission("ms_1", "running", "op_1", mission.StatusAwaiting)
	ms.StartedAt = &started

	board := boardWith([]mission.Operation{testOperation("op_1", "T", 0)}, []mission.Mission{ms})
	board.lane = 2

	cmd := board.moveCardLeft()
	if cmd == nil {
		t.Fatal("expected a command")
	}

	if _, ok := cmd().(resumePromptMsg); !ok {
		t.Errorf("got %T, want resumePromptMsg", cmd())
	}
}

// A draft moving into progress launches, which needs no dialog.
func TestMovingADraftIntoProgressMovesDirectly(t *testing.T) {
	board := boardWith([]mission.Operation{testOperation("op_1", "T", 0)},
		[]mission.Mission{testMission("ms_1", "draft", "op_1", mission.StatusBriefing)})

	cmd := board.moveCardRight()
	if cmd == nil {
		t.Fatal("expected a command")
	}

	move, ok := cmd().(moveMissionMsg)
	if !ok {
		t.Fatalf("got %T, want moveMissionMsg", cmd())
	}

	if move.To != mission.StatusActive {
		t.Errorf("To = %q, want active", move.To)
	}
}

// Moving a card should not silently no-op at the ends of the board.
func TestMovingAtTheEdgeDoesNothing(t *testing.T) {
	board := boardWith([]mission.Operation{testOperation("op_1", "T", 0)},
		[]mission.Mission{testMission("ms_1", "draft", "op_1", mission.StatusBriefing)})

	if cmd := board.moveCardLeft(); cmd != nil {
		if msg := cmd(); msg != nil {
			t.Errorf("moving left from the first lane produced %T", msg)
		}
	}
}

func TestBoardFilterLimitsVisibleMissions(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "One", 0), testOperation("op_2", "Two", 1)}
	missions := []mission.Mission{
		testMission("ms_1", "a", "op_1", mission.StatusBriefing),
		testMission("ms_2", "b", "op_2", mission.StatusBriefing),
	}

	board := boardWith(operations, missions)

	if got := len(board.missionsIn(0)); got != 2 {
		t.Fatalf("unfiltered lane has %d missions, want 2", got)
	}

	board.SetFilter("op_2")

	visible := board.missionsIn(0)
	if len(visible) != 1 || visible[0].ID != "ms_2" {
		t.Errorf("filtered lane = %+v", visible)
	}

	if label := board.FilterLabel(); !strings.Contains(label, "Two") {
		t.Errorf("FilterLabel = %q, want it to name the operation", label)
	}

	board.clearFilter()

	if got := len(board.missionsIn(0)); got != 2 {
		t.Errorf("clearing the filter left %d missions", got)
	}
}

// The selection must survive the data changing underneath it, which happens on every
// event from the daemon.
func TestSelectionSurvivesMissionsDisappearing(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "T", 0)}
	missions := []mission.Mission{
		testMission("ms_1", "a", "op_1", mission.StatusBriefing),
		testMission("ms_2", "b", "op_1", mission.StatusBriefing),
		testMission("ms_3", "c", "op_1", mission.StatusBriefing),
	}

	board := boardWith(operations, missions)
	board.selectLast()

	if _, ok := board.Selected(); !ok {
		t.Fatal("expected a selection")
	}

	// The daemon reports that everything is gone.
	board.SetSnapshot(mission.Snapshot{Operations: operations})

	if _, ok := board.Selected(); ok {
		t.Error("nothing should be selected in an empty board")
	}

	board.SetSnapshot(mission.Snapshot{Operations: operations, Missions: missions[:1]})

	selected, ok := board.Selected()
	if !ok || selected.ID != "ms_1" {
		t.Errorf("selection did not recover: %+v %v", selected, ok)
	}
}

// Every key the board declares must reach a handler.
//
// This walks the keymap struct rather than the help groups. Checking only what appears in
// help is what previously let a declared binding ship with no implementation: it did
// nothing, and nothing failed.
func TestEveryBoardBindingHasAHandler(t *testing.T) {
	board := keys.NewBoard()

	declared := []struct {
		name    string
		binding key.Binding
	}{
		{"Left", board.Left},
		{"Right", board.Right},
		{"Up", board.Up},
		{"Down", board.Down},
		{"MoveLeft", board.MoveLeft},
		{"MoveRight", board.MoveRight},
		{"ReorderUp", board.ReorderUp},
		{"ReorderDn", board.ReorderDn},
		{"Lane", board.Lane},
		{"First", board.First},
		{"Last", board.Last},
		{"Open", board.Open},
		{"Message", board.Message},
		{"New", board.New},
		{"Edit", board.Edit},
		{"Delete", board.Delete},
		{"TogglePlan", board.TogglePlan},
		{"Queue", board.Queue},
		{"Take", board.Take},
		{"TakeFresh", board.TakeFresh},
		{"ToggleDone", board.ToggleDone},
		{"Status", board.Status},
		{"Filter", board.Filter},
		{"Clear", board.Clear},
		{"Orientation", board.Orientation},
	}

	for _, item := range declared {
		for _, k := range item.binding.Keys() {
			// The digit keys are handled by a range check rather than the table.
			if len(k) == 1 && k[0] >= '1' && k[0] <= '5' {
				continue
			}

			if _, ok := boardActions[k]; !ok {
				t.Errorf("Board.%s binds %q but no handler answers it", item.name, k)
			}
		}
	}
}

// Every handler must be reachable from a declared binding, or it is dead code that looks
// like a feature.
func TestEveryBoardHandlerIsBound(t *testing.T) {
	bound := map[string]bool{}

	for _, binding := range keys.All() {
		for _, k := range binding.Keys() {
			bound[k] = true
		}
	}

	for k := range boardActions {
		if !bound[k] {
			t.Errorf("handler for %q is not reachable from any declared binding", k)
		}
	}
}

// Moving a card two lanes has to move the same card twice. The daemon decides where a
// moved mission lands, so the cursor can only catch up on the next snapshot; without
// following it, a second press acts on whatever else is under the cursor.
func TestMovingACardTwiceFollowsTheSameCard(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "T", 0)}

	// The target lane already holds cards, so an unfollowed cursor would land wrong.
	missions := []mission.Mission{
		testMission("ms_move", "moving", "op_1", mission.StatusAwaiting),
		testMission("ms_other1", "other one", "op_1", mission.StatusDebrief),
		testMission("ms_other2", "other two", "op_1", mission.StatusDebrief),
	}

	board := boardWith(operations, missions)
	board.lane = 2

	cmd := board.moveCardRight()
	if cmd == nil {
		t.Fatal("expected a command")
	}

	move, ok := cmd().(moveMissionMsg)
	if !ok || move.Mission.ID != "ms_move" {
		t.Fatalf("first move = %+v", cmd())
	}

	// The daemon appends the moved card to the end of its new lane.
	moved := missions[0]
	moved.Status = mission.StatusDebrief
	moved.Order = 99

	board.SetSnapshot(mission.Snapshot{
		Operations: operations,
		Missions:   []mission.Mission{moved, missions[1], missions[2]},
	})

	selected, ok := board.Selected()
	if !ok || selected.ID != "ms_move" {
		t.Fatalf("selection did not follow the card: %+v", selected)
	}

	cmd = board.moveCardRight()
	if cmd == nil {
		t.Fatal("expected a second command")
	}

	second, ok := cmd().(moveMissionMsg)
	if !ok {
		t.Fatalf("second move = %T", cmd())
	}

	if second.Mission.ID != "ms_move" {
		t.Errorf("second move acted on %q, want the same card", second.Mission.ID)
	}

	if second.To != mission.StatusClosed {
		t.Errorf("second move went to %q, want done", second.To)
	}
}

// A card that disappears must not leave the selection hunting for it forever.
func TestFollowGivesUpOnAMissingMission(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "T", 0)}
	board := boardWith(operations, []mission.Mission{testMission("ms_1", "a", "op_1", mission.StatusBriefing)})

	board.Follow("ms_gone")
	board.SetSnapshot(mission.Snapshot{Operations: operations})

	if board.follow != "" {
		t.Errorf("follow = %q, want it cleared", board.follow)
	}
}

func TestEveryOperationBindingHasAHandler(t *testing.T) {
	view := NewOperations()

	for _, group := range view.keys.FullHelp() {
		for _, b := range group {
			for _, k := range b.Keys() {
				if _, ok := operationActions[k]; !ok {
					t.Errorf("key %q is bound to %q but has no handler", k, b.Help().Key)
				}
			}
		}
	}
}

// The board renders before any window-size message has arrived, so it must tolerate a
// zero size rather than panicking.
func TestBoardRendersAtZeroSize(t *testing.T) {
	board := NewBoard()
	board.SetSnapshot(mission.Snapshot{
		Operations: []mission.Operation{testOperation("op_1", "T", 0)},
		Missions:   []mission.Mission{testMission("ms_1", "a", "op_1", mission.StatusBriefing)},
	})

	if out := board.View(); out == "" {
		t.Error("expected some output")
	}
}

func TestOperationsViewRendersEmptyState(t *testing.T) {
	view := NewOperations()
	view.SetSize(120, 30)
	view.SetSnapshot(mission.Snapshot{})

	out := view.View()
	if !strings.Contains(out, "No operations yet") {
		t.Errorf("expected an empty-state hint:\n%s", out)
	}
}

func TestOperationsViewShowsRepoAndMissionCounts(t *testing.T) {
	operation := testOperation("op_1", "Discussions API", 0)
	operation.Summary = "wire discussions through"
	operation.Repos = []mission.Repo{{Name: "weave", Path: "/dev/weave", DefaultBranch: "main"}}

	view := NewOperations()
	view.SetSize(140, 30)
	view.SetSnapshot(mission.Snapshot{
		Operations: []mission.Operation{operation},
		Missions: []mission.Mission{
			testMission("ms_1", "a", "op_1", mission.StatusBriefing),
			testMission("ms_2", "b", "op_1", mission.StatusClosed),
		},
	})

	out := view.View()

	for _, want := range []string{"Discussions API", "wire discussions through", "weave", "main", "briefing", "closed"} {
		if !strings.Contains(out, want) {
			t.Errorf("operation detail missing %q:\n%s", want, out)
		}
	}
}

// parseRepoLines is how the operation form turns typed paths into repo records.
func TestParseRepoLines(t *testing.T) {
	repos := parseRepoLines("  /dev/weave  \n\n/dev/cloud-services/apps/core/service/azure-tf/\n")

	if len(repos) != 2 {
		t.Fatalf("len = %d, want 2: %+v", len(repos), repos)
	}

	if repos[0].Name != "weave" || repos[0].Path != "/dev/weave" {
		t.Errorf("first repo = %+v", repos[0])
	}

	// A trailing slash must not produce an empty name.
	if repos[1].Name != "azure-tf" {
		t.Errorf("second repo name = %q, want azure-tf", repos[1].Name)
	}
}

// enterKey is the key message bubbletea delivers for return.
func enterKey() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyEnter} }

// operationFormWith returns an operation form focused on its repo field, completing
// against a fixed set of checkouts so the test never walks a filesystem.
func operationFormWith(candidates []git.Candidate) *operationForm {
	form := newOperationForm(mission.Operation{}, Options{})
	form.repos.repoRoots = []string{"/dev"}
	form.repos.findRepos = func(fragment string) []git.Candidate {
		return git.Match(candidates, fragment)
	}

	// Two tabs is how the user reaches the repo field.
	form.moveField(1)
	form.moveField(1)

	return form
}

// Typing part of a repo's name is the whole point of the field: one match should
// become a full path with no further ceremony, and leave a line to type the next
// repo on.
func TestOperationFormCompletesAUniqueRepoFragment(t *testing.T) {
	form := operationFormWith([]git.Candidate{
		{Path: "/dev/mono/apps/azure-tf", Name: "azure-tf", Rel: "mono/apps/azure-tf"},
	})
	form.repos.SetValue("azure")

	next, cmd := form.Update(enterKey())

	if next != modal(form) || cmd != nil {
		t.Fatalf("completion should stay in the form, got %T and cmd %v", next, cmd != nil)
	}

	lines := form.repos.Lines()
	if len(lines) != 2 || lines[0] != "/dev/mono/apps/azure-tf" || lines[1] != "" {
		t.Fatalf("repos = %q, want the full path and an empty line after it", lines)
	}

	if form.repos.Line() != 1 {
		t.Errorf("cursor on line %d, want the new line 1", form.repos.Line())
	}

	if form.err != "" {
		t.Errorf("unexpected error: %q", form.err)
	}
}

// An exact name wins outright, or every "bob" would open a picker because
// "bob.next" also matches.
func TestOperationFormTakesAnExactNameOverALongerMatch(t *testing.T) {
	form := operationFormWith([]git.Candidate{
		{Path: "/dev/bob.next", Name: "bob.next", Rel: "bob.next"},
		{Path: "/dev/bob", Name: "bob", Rel: "bob"},
	})
	form.repos.SetValue("bob")

	next, _ := form.Update(enterKey())

	if next != modal(form) {
		t.Fatalf("got %T, want the form", next)
	}

	if got := form.repos.Lines()[0]; got != "/dev/bob" {
		t.Errorf("line = %q, want /dev/bob", got)
	}
}

func TestOperationFormPicksBetweenAmbiguousRepos(t *testing.T) {
	form := operationFormWith([]git.Candidate{
		{Path: "/dev/mono/labs/pipeline", Name: "pipeline", Rel: "mono/labs/pipeline"},
		{Path: "/dev/mono/apps/pipeline", Name: "pipeline", Rel: "mono/apps/pipeline"},
	})
	form.repos.SetValue("pipeline")

	next, _ := form.Update(enterKey())

	picker, ok := next.(*listModal)
	if !ok {
		t.Fatalf("got %T, want a picker", next)
	}

	if len(picker.items) != 2 {
		t.Fatalf("picker has %d items, want 2", len(picker.items))
	}

	// Canceling must land back in the form: the alternative is losing the name and
	// summary already typed.
	if back, _ := picker.Update(tea.KeyMsg{Type: tea.KeyEsc}); back != modal(form) {
		t.Fatalf("esc gave %T, want the form back", back)
	}

	picker.Update(keyMsg("j"))
	want := picker.items[1].Key

	after, cmd := picker.Update(enterKey())
	if cmd != nil {
		cmd()
	}

	if after != modal(form) {
		t.Fatalf("picking gave %T, want the form back", after)
	}

	if got := form.repos.Lines()[0]; got != want {
		t.Errorf("line = %q, want the picked %q", got, want)
	}
}

// A short fragment can match more checkouts than the picker can show, and a list cut
// off silently would read as the complete answer.
func TestRepoPickerReportsWhatItLeavesOut(t *testing.T) {
	candidates := make([]git.Candidate, 0, maxRepoChoices*2)
	for i := range maxRepoChoices * 2 {
		name := fmt.Sprintf("svc-%02d", i)
		candidates = append(candidates, git.Candidate{Path: "/dev/" + name, Name: name, Rel: name})
	}

	form := operationFormWith(candidates)
	form.repos.SetValue("svc")

	next, _ := form.Update(enterKey())

	picker, ok := next.(*listModal)
	if !ok {
		t.Fatalf("got %T, want a picker", next)
	}

	if len(picker.items) != maxRepoChoices {
		t.Errorf("picker shows %d items, want %d", len(picker.items), maxRepoChoices)
	}

	if !strings.Contains(picker.hint, fmt.Sprintf("%d matches", len(candidates))) {
		t.Errorf("hint = %q, want the total match count", picker.hint)
	}
}

func TestOperationFormReportsAFragmentThatMatchesNothing(t *testing.T) {
	form := operationFormWith([]git.Candidate{{Path: "/dev/weave", Name: "weave", Rel: "weave"}})
	form.repos.SetValue("nope")

	next, _ := form.Update(enterKey())

	if next != modal(form) {
		t.Fatalf("got %T, want the form", next)
	}

	if !strings.Contains(form.err, "nope") || !strings.Contains(form.err, "/dev") {
		t.Errorf("err = %q, want it to name the fragment and where it looked", form.err)
	}

	// The typed text is left alone, so it can be corrected rather than retyped.
	if got := form.repos.Lines()[0]; got != "nope" {
		t.Errorf("line = %q, want it untouched", got)
	}
}

// Pasting a full path has to keep working, without a search.
func TestOperationFormAcceptsAPathThatAlreadyExists(t *testing.T) {
	dir := t.TempDir()

	form := operationFormWith(nil)
	form.repos.findRepos = func(string) []git.Candidate {
		t.Error("an existing path should not need a search")

		return nil
	}
	form.repos.SetValue(dir)

	form.Update(enterKey())

	if got := form.repos.Lines()[0]; got != dir {
		t.Errorf("line = %q, want %q", got, dir)
	}

	if form.err != "" {
		t.Errorf("unexpected error: %q", form.err)
	}
}

// Enter on a blank line still means newline, so a stray press cannot raise an error.
func TestOperationFormEnterOnABlankRepoLineAddsALine(t *testing.T) {
	form := operationFormWith(nil)
	form.repos.SetValue("/dev/weave\n")

	form.Update(enterKey())

	if form.err != "" {
		t.Errorf("unexpected error: %q", form.err)
	}

	if got := len(form.repos.Lines()); got != 3 {
		t.Errorf("%d lines, want 3: %q", got, form.repos.Lines())
	}
}

// A fragment nobody completed is a typo. Saving it would store a path the daemon
// cannot resolve and put the failure off until the first launch.
func TestOperationFormRefusesAnUncompletedRepoLine(t *testing.T) {
	form := operationFormWith(nil)
	form.name.SetValue("Discussions API")
	form.repos.SetValue("/dev/weave\nazure")

	next, cmd := form.submit()

	if cmd != nil {
		t.Fatal("an operation with an uncompleted repo line should not submit")
	}

	if next != modal(form) {
		t.Fatalf("got %T, want the form", next)
	}

	if !strings.Contains(form.err, "azure") {
		t.Errorf("err = %q, want it to name the offending line", form.err)
	}

	if form.field != fieldOperationRepos {
		t.Errorf("focused field = %d, want the repo field %d", form.field, fieldOperationRepos)
	}

	form.repos.SetValue("/dev/weave")

	if _, cmd := form.submit(); cmd == nil {
		t.Error("an operation whose repos are all full paths should submit")
	}
}

// Completing the line the cursor is on, rather than the last one, is what makes the
// field editable after the fact.
func TestOperationFormCompletesTheLineUnderTheCursor(t *testing.T) {
	form := operationFormWith([]git.Candidate{{Path: "/dev/weave", Name: "weave", Rel: "weave"}})
	form.repos.SetLines([]string{"weave", "/dev/already-full"}, 0)

	form.Update(enterKey())

	lines := form.repos.Lines()
	if lines[0] != "/dev/weave" || lines[1] != "/dev/already-full" {
		t.Errorf("repos = %q, want only the first line completed", lines)
	}
}

// The form must not offer plan mode for an agent that has none, and must not carry a
// stale flag across a change of agent.
func TestMissionFormPlanModeByTool(t *testing.T) {
	cases := []struct {
		name     string
		tool     mission.Tool
		wantPlan bool
	}{
		{name: "codex keeps plan mode", tool: mission.ToolCodex, wantPlan: true},
		{name: "opencode keeps plan mode", tool: mission.ToolOpencode, wantPlan: true},
		{name: "agy drops plan mode", tool: mission.ToolAgy},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			operations := []mission.Operation{testOperation("op_1", "T", 0)}

			form := newMissionForm(mission.Mission{Tool: mission.ToolClaude, PlanMode: true},
				operations, "op_1", Options{}, nil, time.Time{})
			form.name.SetValue("mission")
			form.prompt.SetValue("do it")
			form.planModel = "planner"

			form.tool = tc.tool

			_, cmd := form.submit(false)
			if cmd == nil {
				t.Fatal("expected the form to submit")
			}

			msg, ok := cmd().(submitMissionMsg)
			if !ok {
				t.Fatalf("got %T, want submitMissionMsg", cmd())
			}

			if msg.PlanMode != tc.wantPlan {
				t.Errorf("PlanMode = %v, want %v", msg.PlanMode, tc.wantPlan)
			}

			if got := msg.PlanModel != ""; got != tc.wantPlan {
				t.Errorf("PlanModel = %q, sent only for a mission that plans", msg.PlanModel)
			}
		})
	}
}

func TestMissionFormPlanModeUnavailabilityReason(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "T", 0)}

	form := newMissionForm(mission.Mission{Tool: mission.ToolClaude, PlanMode: true}, operations, "op_1", Options{}, nil, time.Time{})
	if !strings.Contains(form.planValue(), "plan first") {
		t.Fatalf("claude plan mode should be available: %s", form.planValue())
	}

	form.cycleTool(keyRight)
	if form.tool != mission.ToolCodex {
		t.Fatalf("tool = %s, want codex", form.tool)
	}
	if !form.planMode || !strings.Contains(form.planValue(), "plan first") {
		t.Errorf("codex plan mode should be available: %s", form.planValue())
	}

	form.cycleTool(keyRight)
	if form.tool != mission.ToolAgy {
		t.Fatalf("tool = %s, want agy", form.tool)
	}
	if form.planMode {
		t.Error("cycling to agy must drop plan mode")
	}
	if !strings.Contains(form.planValue(), "agy plan mode is not supported in q") {
		t.Errorf("planValue() = %q, want mention of agy", form.planValue())
	}
}

// The planning model and effort are chosen from the same catalog as the model
// itself, are offered only while plan mode is on, and do not survive a change of
// agent, whose models mean nothing to the next one.
func TestMissionFormPlanModel(t *testing.T) {
	models := map[mission.Tool]mission.ModelSet{
		mission.ToolClaude: {Default: "opus", Options: []mission.ModelOption{
			{Value: "opus", Efforts: []string{"low", "high"}},
			{Value: "fable", Efforts: []string{"high"}},
			{Value: "haiku"},
		}},
	}
	operations := []mission.Operation{testOperation("op_1", "T", 0)}

	newForm := func(plan bool) *missionForm {
		return newMissionForm(mission.Mission{Tool: mission.ToolClaude, PlanMode: plan},
			operations, "op_1", Options{Models: models}, nil, time.Time{})
	}

	cases := []struct {
		name       string
		plan       bool
		act        func(*missionForm)
		wantModel  string
		wantEffort string
		wantHidden bool
	}{
		{
			name:       "hidden without plan mode",
			act:        func(*missionForm) {},
			wantHidden: true,
		},
		{
			name: "starts on the implementing model",
			plan: true,
			act:  func(*missionForm) {},
		},
		{
			name:      "cycles through the catalog",
			plan:      true,
			act:       func(f *missionForm) { f.cyclePlanModel(keyRight); f.cyclePlanModel(keyRight) },
			wantModel: "fable",
		},
		{
			name:      "wraps back to none",
			plan:      true,
			act:       func(f *missionForm) { f.cyclePlanModel(keyRight); f.cyclePlanModel(keyLeft) },
			wantModel: "",
		},
		{
			name: "takes an effort the planning model accepts",
			plan: true,
			act: func(f *missionForm) {
				f.cyclePlanModel(keyRight)
				f.cyclePlanEffort(keyRight)
			},
			wantModel:  "opus",
			wantEffort: "low",
		},
		{
			name: "drops an effort the next planning model does not accept",
			plan: true,
			act: func(f *missionForm) {
				f.cyclePlanModel(keyRight)
				f.cyclePlanEffort(keyRight)
				f.cyclePlanModel(keyRight)
			},
			wantModel: "fable",
		},
		{
			name: "no effort without a planning model",
			plan: true,
			act:  func(f *missionForm) { f.cyclePlanEffort(keyRight) },
		},
		{
			name: "cleared by a change of agent",
			plan: true,
			act: func(f *missionForm) {
				f.cyclePlanModel(keyRight)
				f.cycleTool(keyRight)
			},
		},
		{
			name: "set from the picker",
			plan: true,
			act: func(f *missionForm) {
				picker, ok := f.showPlanModelPicker().(*modelPicker)
				if !ok {
					panic("showPlanModelPicker did not return a model picker")
				}

				picker.pick("haiku")
			},
			wantModel: "haiku",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := newForm(tc.plan)
			implementing := form.model

			tc.act(form)

			if form.planModel != tc.wantModel || form.planEffort != tc.wantEffort {
				t.Errorf("plan = %q/%q, want %q/%q", form.planModel, form.planEffort, tc.wantModel, tc.wantEffort)
			}

			if form.tool == mission.ToolClaude && form.model != implementing {
				t.Errorf("model = %q, the implementing model must not move with the planning one", form.model)
			}

			if got := form.hidden(fieldMissionPlanModel); got != tc.wantHidden {
				t.Errorf("hidden(plan model) = %v, want %v", got, tc.wantHidden)
			}
		})
	}
}

// Focus must step over the planning fields when they are not drawn, in both
// directions.
func TestMissionFormSkipsHiddenPlanFields(t *testing.T) {
	cases := []struct {
		name  string
		plan  bool
		delta int
		from  int
		want  int
	}{
		{name: "forward without plan mode", from: fieldMissionPlan, delta: 1, want: fieldMissionRepos},
		{name: "back without plan mode", from: fieldMissionRepos, delta: -1, want: fieldMissionPlan},
		{name: "forward with plan mode", plan: true, from: fieldMissionPlan, delta: 1, want: fieldMissionPlanTool},
		{name: "back with plan mode", plan: true, from: fieldMissionRepos, delta: -1, want: fieldMissionPlanEffort},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := newMissionForm(mission.Mission{Tool: mission.ToolClaude, PlanMode: tc.plan},
				[]mission.Operation{testOperation("op_1", "T", 0)}, "op_1", Options{}, nil, time.Time{})
			form.focusField(tc.from)

			form.moveField(tc.delta)

			if form.field != tc.want {
				t.Errorf("field = %d, want %d", form.field, tc.want)
			}
		})
	}
}

func TestMissionFormRequiresNameAndPrompt(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "T", 0)}
	form := newMissionForm(mission.Mission{}, operations, "op_1", Options{}, nil, time.Time{})

	if _, cmd := form.submit(false); cmd != nil {
		t.Error("a nameless mission should not submit")
	}

	form.name.SetValue("mission")

	if _, cmd := form.submit(false); cmd != nil {
		t.Error("a mission with no prompt should not submit")
	}

	form.prompt.SetValue("do it")

	if _, cmd := form.submit(false); cmd == nil {
		t.Error("a complete mission should submit")
	}
}

func TestMissionFormCompletesAndSubmitsAdditionalRepos(t *testing.T) {
	operations := []mission.Operation{testOperation("op_1", "Misc", 0)}
	form := newMissionForm(mission.Mission{}, operations, "op_1", Options{}, nil, time.Time{})
	form.name.SetValue("small mission")
	form.prompt.SetValue("do it")
	form.repos.repoRoots = []string{"/dev"}
	form.repos.findRepos = func(fragment string) []git.Candidate {
		return git.Match([]git.Candidate{{Path: "/dev/mac", Name: "mac", Rel: "mac"}}, fragment)
	}
	form.repos.SetValue("mac")
	form.focusField(fieldMissionRepos)

	next, _ := form.Update(enterKey())
	if next != modal(form) {
		t.Fatalf("completion returned %T, want mission form", next)
	}

	_, cmd := form.submit(false)
	if cmd == nil {
		t.Fatal("expected the form to submit")
	}

	msg, ok := cmd().(submitMissionMsg)
	if !ok {
		t.Fatalf("got %T, want submitMissionMsg", cmd())
	}

	if len(msg.ExtraRepos) != 1 || msg.ExtraRepos[0].Path != "/dev/mac" {
		t.Fatalf("ExtraRepos = %+v, want mac", msg.ExtraRepos)
	}
}

func TestMissionFormLocksAdditionalReposWhileLaunching(t *testing.T) {
	ms := testMission("ms_1", "running", "op_1", mission.StatusActive)
	ms.ExtraRepos = []mission.Repo{{Name: "mac", Path: "/dev/mac"}}
	form := newMissionForm(ms, []mission.Operation{testOperation("op_1", "T", 0)}, "op_1", Options{}, nil, time.Time{})
	form.focusField(fieldMissionRepos)

	form.Update(keyMsg("x"))

	if form.repos.Value() != "/dev/mac" {
		t.Errorf("locked repos changed to %q", form.repos.Value())
	}

	if !strings.Contains(form.repoHelp(), "fixed once launched") {
		t.Errorf("repo help does not explain the lock: %q", form.repoHelp())
	}
}

// Tool and plan mode are baked into a running agent's arguments, so the form must not
// offer to change them after launch.
func TestMissionFormFixesToolAfterLaunch(t *testing.T) {
	started := time.Now()

	ms := testMission("ms_1", "running", "op_1", mission.StatusActive)
	ms.StartedAt = &started

	form := newMissionForm(ms, []mission.Operation{testOperation("op_1", "T", 0)}, "op_1", Options{}, nil, time.Time{})
	before := form.tool

	form.cycleTool(keySpace)

	if form.tool != before {
		t.Errorf("tool changed from %q to %q after launch", before, form.tool)
	}
}

func TestStatusMenuExplainsFinishingCleanup(t *testing.T) {
	started := time.Now()
	ms := testMission("ms_1", "running", "op_1", mission.StatusDebrief)
	ms.StartedAt = &started

	app := &App{board: NewBoard()}
	app.showStatusMenu(ms)

	menu, ok := app.modal.(*listModal)
	if !ok {
		t.Fatalf("modal = %T, want a lane picker", app.modal)
	}

	for _, item := range menu.items {
		if item.Key == string(mission.StatusClosed) {
			if !strings.Contains(item.Detail, "reclaims worktrees") {
				t.Errorf("done detail = %q", item.Detail)
			}

			return
		}
	}

	t.Error("done was not offered in the lane picker")
}

func TestDirtyFinishRequiresExplicitConfirmation(t *testing.T) {
	app := &App{board: NewBoard()}
	ms := testMission("ms_1", "running", "op_1", mission.StatusDebrief)

	cmd := app.handleFinishPlan(finishPlanMsg{
		Mission: ms,
		Plan: mission.Plan{
			NeedsForce:   true,
			KeptBranches: []string{"jarush/running"},
		},
	})
	if cmd != nil {
		t.Fatal("a dirty finish should wait for confirmation")
	}

	dialog, ok := app.modal.(*confirmModal)
	if !ok {
		t.Fatalf("modal = %T, want a confirmation", app.modal)
	}

	for _, want := range []string{"Uncommitted changes will be lost", "jarush/running"} {
		if !strings.Contains(dialog.body, want) {
			t.Errorf("confirmation does not mention %q: %s", want, dialog.body)
		}
	}

	if dialog.confirm != "discard and finish" || dialog.onConfirm == nil {
		t.Errorf("confirmation = %q, command nil = %v", dialog.confirm, dialog.onConfirm == nil)
	}
}

func TestCleanFinishNeedsNoConfirmation(t *testing.T) {
	app := &App{board: NewBoard()}
	ms := testMission("ms_1", "running", "op_1", mission.StatusDebrief)

	cmd := app.handleFinishPlan(finishPlanMsg{Mission: ms, Plan: mission.Plan{}})
	if cmd == nil {
		t.Fatal("a clean finish should proceed immediately")
	}

	if app.modal != nil {
		t.Errorf("clean finish opened %T", app.modal)
	}
}

func TestConfirmModalRequiresAnExplicitYes(t *testing.T) {
	var confirmed bool

	dialog := newConfirm("Delete", "sure?", "delete", true, func() tea.Msg {
		confirmed = true

		return nil
	})

	// Anything unrelated leaves it open.
	next, _ := dialog.Update(keyMsg("z"))
	if next == nil {
		t.Fatal("an unrelated key should not dismiss the dialog")
	}

	next, cmd := dialog.Update(keyMsg("n"))
	if next != nil {
		t.Error("n should dismiss the dialog")
	}

	if cmd != nil {
		cmd()
	}

	if confirmed {
		t.Error("n must not confirm")
	}

	dialog = newConfirm("Delete", "sure?", "delete", true, func() tea.Msg {
		confirmed = true

		return nil
	})

	_, cmd = dialog.Update(keyMsg("y"))
	if cmd == nil {
		t.Fatal("y should confirm")
	}

	cmd()

	if !confirmed {
		t.Error("y must confirm")
	}
}

// The resume dialog allows an empty answer, because sometimes only the lane is wrong.
func TestPromptModalEmptySubmission(t *testing.T) {
	var got string

	required := newPrompt("t", "h", "", false, false, func(text string) tea.Cmd {
		got = text

		return nil
	})

	if next, _ := required.submit(); next == nil {
		t.Error("a required prompt should not submit empty")
	}

	optional := newPrompt("t", "h", "", false, true, func(text string) tea.Cmd {
		got = text

		return nil
	})

	if next, _ := optional.submit(); next != nil {
		t.Error("an optional prompt should submit empty")
	}

	if got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestShortDuration(t *testing.T) {
	for _, tc := range []struct {
		in   time.Duration
		want string
	}{
		{30 * time.Second, "30s"},
		{5 * time.Minute, "5m"},
		{3 * time.Hour, "3h"},
		{50 * time.Hour, "2d"},
	} {
		if got := shortDuration(tc.in); got != tc.want {
			t.Errorf("shortDuration(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The keymap constants exist so a typo fails to compile rather than silently disabling
// a control, which only works if they match what the bindings declare.
func TestKeyNameConstantsMatchTheBindings(t *testing.T) {
	form := keys.NewForm()

	pairs := []struct {
		name    string
		binding []string
		want    string
	}{
		{"save", form.Submit.Keys(), keySave},
		{"cancel", form.Cancel.Keys(), keyEsc},
		{"next field", form.Next.Keys(), keyTab},
		{"toggle", form.Toggle.Keys(), keySpace},
	}

	for _, pair := range pairs {
		var found bool

		for _, k := range pair.binding {
			if k == pair.want {
				found = true
			}
		}

		if !found {
			t.Errorf("%s binding %q does not include the constant %q", pair.name, pair.binding, pair.want)
		}
	}
}

// testModels is a catalog shaped like what the daemon serves: claude with an
// effort-taking default and one model that takes none, codex with neither.
func testModels() map[mission.Tool]mission.ModelSet {
	return map[mission.Tool]mission.ModelSet{
		mission.ToolClaude: {
			Default: "opus",
			Options: []mission.ModelOption{
				{Value: "opus", Label: "Opus", Efforts: []string{"low", "high"}},
				{Value: "haiku", Label: "Haiku"},
			},
		},
		mission.ToolCodex: {
			Default:       "gpt-5.1-codex",
			DefaultEffort: "medium",
			Options: []mission.ModelOption{
				{Value: "gpt-5.1-codex", Label: "gpt-5.1-codex", Efforts: []string{"low", "medium"}},
			},
		},
	}
}

// opencodeModels is a catalog shaped like what opencode serves: far more models
// than a cycling selector can reasonably step through.
func opencodeModels() map[mission.Tool]mission.ModelSet {
	options := []mission.ModelOption{
		{Value: "opencode/claude-sonnet-4-5", Label: "Claude Sonnet 4.5", Efforts: []string{"low", "medium", "high"}},
		{Value: "opencode/gpt-5", Label: "GPT-5"},
		{Value: "anthropic/claude-opus-4-1", Label: "Claude Opus 4.1"},
		{Value: "google/gemini-2.5-pro", Label: "Gemini 2.5 Pro"},
		{Value: "deepseek/deepseek-chat", Label: "DeepSeek Chat"},
	}

	return map[mission.Tool]mission.ModelSet{
		mission.ToolOpencode: {Default: options[0].Value, Options: options},
	}
}

// A new mission starts on the model its agent reports, which is what makes the
// board agree with what the agent would have done unprompted.
func TestMissionFormStartsOnTheAgentDefault(t *testing.T) {
	cases := []struct {
		name       string
		tool       mission.Tool
		wantModel  string
		wantEffort string
	}{
		{name: "claude", tool: mission.ToolClaude, wantModel: "opus"},
		{
			name: "codex carries its configured effort too", tool: mission.ToolCodex,
			wantModel: "gpt-5.1-codex", wantEffort: "medium",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
				"op_1", Options{DefaultTool: tc.tool, Models: testModels()}, nil, time.Time{})

			if form.model != tc.wantModel {
				t.Errorf("model = %q, want %q", form.model, tc.wantModel)
			}

			if form.effort != tc.wantEffort {
				t.Errorf("effort = %q, want %q", form.effort, tc.wantEffort)
			}
		})
	}
}

// An existing mission keeps what it was given, including a model the catalog no
// longer lists, because that is what its agent was actually launched with.
func TestMissionFormKeepsAnExistingModel(t *testing.T) {
	form := newMissionForm(
		mission.Mission{ID: "ms_1", Tool: mission.ToolClaude, Model: "retired-model", Effort: "high"},
		[]mission.Operation{testOperation("op_1", "T", 0)}, "op_1",
		Options{Models: testModels()}, nil, time.Time{},
	)

	if form.model != "retired-model" {
		t.Errorf("model = %q, want the stored one", form.model)
	}
}

func TestMissionFormCyclesModelAndEffort(t *testing.T) {
	cases := []struct {
		name string
		// steps are the fields to cycle, in order.
		steps      []int
		wantModel  string
		wantEffort string
	}{
		{
			name:      "cycling the model moves through the agent's list",
			steps:     []int{fieldMissionModel},
			wantModel: "haiku",
		},
		{
			name:      "cycling wraps back around",
			steps:     []int{fieldMissionModel, fieldMissionModel},
			wantModel: "opus",
		},
		{
			name:       "effort steps off the model's own default",
			steps:      []int{fieldMissionEffort},
			wantModel:  "opus",
			wantEffort: "low",
		},
		{
			name:       "effort keeps stepping through the model's levels",
			steps:      []int{fieldMissionEffort, fieldMissionEffort},
			wantModel:  "opus",
			wantEffort: "high",
		},
		{
			name: "an effort is dropped by a model that takes none",
			// Set an effort, then move to haiku, which reports no effort levels.
			steps:      []int{fieldMissionEffort, fieldMissionModel},
			wantModel:  "haiku",
			wantEffort: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
				"op_1", Options{DefaultTool: mission.ToolClaude, Models: testModels()}, nil, time.Time{})

			for _, field := range tc.steps {
				form.focusField(field)
				form.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" ")})
			}

			if form.model != tc.wantModel {
				t.Errorf("model = %q, want %q", form.model, tc.wantModel)
			}

			if form.effort != tc.wantEffort {
				t.Errorf("effort = %q, want %q", form.effort, tc.wantEffort)
			}
		})
	}
}

// Switching agent must re-choose from the new agent's list: an opus on a codex
// mission would be rejected at launch, in a detached pane.
func TestMissionFormResetsModelWhenAgentChanges(t *testing.T) {
	form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
		"op_1", Options{DefaultTool: mission.ToolClaude, Models: testModels()}, nil, time.Time{})

	if form.model != "opus" {
		t.Fatalf("model = %q, want opus to start", form.model)
	}

	form.cycleTool(keySpace)

	if form.tool != mission.ToolCodex {
		t.Fatalf("tool = %q, want codex", form.tool)
	}

	if form.model != "gpt-5.1-codex" {
		t.Errorf("model = %q, want codex's own default", form.model)
	}

	if form.effort != "medium" {
		t.Errorf("effort = %q, want codex's own default", form.effort)
	}
}

// A launched mission's model is fixed, like its tool and plan mode.
func TestMissionFormFreezesModelAfterLaunch(t *testing.T) {
	started := time.Now()
	form := newMissionForm(
		mission.Mission{
			ID: "ms_1", Tool: mission.ToolClaude, Model: "opus", Effort: "high",
			StartedAt: &started,
		},
		[]mission.Operation{testOperation("op_1", "T", 0)}, "op_1",
		Options{Models: testModels()}, nil, time.Time{},
	)

	form.cycleModel(keySpace)
	form.cycleEffort(keySpace)

	if form.model != "opus" || form.effort != "high" {
		t.Errorf("model/effort = %q/%q, want them unchanged", form.model, form.effort)
	}
}

// The catalog arrives after the form opens, so a form built before the first
// fetch must take the default once it lands rather than staying blank.
func TestMissionFormAdoptsModelsWhenTheyArrive(t *testing.T) {
	form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
		"op_1", Options{DefaultTool: mission.ToolClaude}, nil, time.Time{})

	if form.model != "" {
		t.Fatalf("model = %q, want it empty before any fetch", form.model)
	}

	form.setModels(testModels())

	if form.model != "opus" {
		t.Errorf("model = %q, want the default once the catalog arrives", form.model)
	}
}

// A model the human already chose must survive a later fetch.
func TestMissionFormKeepsChoiceWhenModelsRefresh(t *testing.T) {
	form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
		"op_1", Options{DefaultTool: mission.ToolClaude, Models: testModels()}, nil, time.Time{})

	form.focusField(fieldMissionModel)
	form.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" ")})

	if form.model != "haiku" {
		t.Fatalf("model = %q, want haiku after cycling", form.model)
	}

	form.setModels(testModels())

	if form.model != "haiku" {
		t.Errorf("model = %q, want the chosen model to survive a refresh", form.model)
	}
}

func TestMissionFormSubmitsModelAndEffort(t *testing.T) {
	form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
		"op_1", Options{DefaultTool: mission.ToolClaude, Models: testModels()}, nil, time.Time{})
	form.name.SetValue("mission")
	form.prompt.SetValue("do it")
	form.effort = "high"

	_, cmd := form.submit(false)
	if cmd == nil {
		t.Fatal("expected the form to submit")
	}

	msg, ok := cmd().(submitMissionMsg)
	if !ok {
		t.Fatalf("got %T, want submitMissionMsg", cmd())
	}

	if msg.Model != "opus" || msg.Effort != "high" {
		t.Errorf("model/effort = %q/%q, want opus/high", msg.Model, msg.Effort)
	}
}

// opencodeFormWith returns a new-mission form on the opencode agent, focused on
// its model field.
func opencodeFormWith() *missionForm {
	form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
		"op_1", Options{DefaultTool: mission.ToolOpencode, Models: opencodeModels()}, nil, time.Time{})
	form.name.SetValue("mission")
	form.prompt.SetValue("do it")
	form.focusField(fieldMissionModel)

	return form
}

// Enter on the model field opens the whole catalog, which is what makes a list
// the size of opencode's reachable from a keyboard: cycling would take forever,
// and the picker lets the user type to narrow it.
func TestMissionFormEnterOnModelOpensThePicker(t *testing.T) {
	form := opencodeFormWith()

	next, cmd := form.Update(enterKey())
	if cmd != nil {
		t.Fatal("opening the picker should not run a command")
	}

	picker, ok := next.(*modelPicker)
	if !ok {
		t.Fatalf("enter opened %T, want the model picker", next)
	}

	if len(picker.matches()) != len(opencodeModels()[mission.ToolOpencode].Options) {
		t.Errorf("picker shows %d matches, want the whole catalog", len(picker.matches()))
	}

	if picker.parent != form {
		t.Error("picker should return to the form it was opened from")
	}

	if !strings.Contains(picker.View(90, 40), "opencode/claude-sonnet-4-5") {
		t.Errorf("picker view is missing the catalog:\n%s", picker.View(90, 40))
	}
}

// The model field does not submit the form on enter, and the picker is a no-op
// before a catalog exists or after launch, matching the way the model choice is
// fixed once an agent is running.
func TestMissionFormEnterOnModelIsNoopWithoutACatalog(t *testing.T) {
	form := newMissionForm(mission.Mission{}, []mission.Operation{testOperation("op_1", "T", 0)},
		"op_1", Options{DefaultTool: mission.ToolOpencode}, nil, time.Time{})
	form.name.SetValue("mission")
	form.prompt.SetValue("do it")
	form.focusField(fieldMissionModel)

	next, cmd := form.Update(enterKey())
	if cmd != nil {
		t.Fatal("enter produced a command with no catalog")
	}

	if next != modal(form) {
		t.Fatalf("enter opened %T, want the form to stay put", next)
	}
}

func TestMissionFormEnterOnModelIsNoopAfterLaunch(t *testing.T) {
	started := time.Now()
	form := newMissionForm(
		mission.Mission{ID: "ms_1", Tool: mission.ToolOpencode, Model: "opencode/gpt-5", StartedAt: &started},
		[]mission.Operation{testOperation("op_1", "T", 0)}, "op_1",
		Options{Models: opencodeModels()}, nil, time.Time{},
	)
	form.focusField(fieldMissionModel)

	next, cmd := form.Update(enterKey())
	if cmd != nil {
		t.Fatal("enter after launch produced a command")
	}

	if next != modal(form) {
		t.Fatalf("enter after launch opened %T, want the form", next)
	}
}

// The model row explains the enter binding so a user who never reads the footer
// can still find the picker.
func TestMissionFormModelRowHintsAtThePicker(t *testing.T) {
	form := opencodeFormWith()

	if !strings.Contains(form.View(90, 40), "enter to choose from the full list") {
		t.Errorf("focused model row does not hint at the picker:\n%s", form.View(90, 40))
	}

	form.focusField(fieldMissionName)

	if strings.Contains(form.View(90, 40), "enter to choose from the full list") {
		t.Errorf("the hint should follow the model field, not the name field")
	}
}

// A fragment matches any model whose id or label contains it, not only models
// that begin with it, and the catalog order survives for everything that does.
func TestModelPickerFiltersBySubstring(t *testing.T) {
	form := opencodeFormWith()
	next, _ := form.Update(enterKey())
	picker := next.(*modelPicker)

	picker.Update(keyMsg("clau"))

	got := picker.matches()
	want := []string{"opencode/claude-sonnet-4-5", "anthropic/claude-opus-4-1"}
	if !slices.Equal(optionValues(got), want) {
		t.Fatalf("matches = %q, want %q", optionValues(got), want)
	}

	// A fragment that appears only mid-id still matches: "sonnet" is nowhere
	// near the start of opencode/claude-sonnet-4-5.
	picker.query.SetValue("sonnet")

	if got := picker.matches(); len(got) != 1 || got[0].Value != "opencode/claude-sonnet-4-5" {
		t.Fatalf("matches = %+v, want only the sonnet model", got)
	}
}

// Enter takes the highlighted model into the form and drops an effort the new
// model does not accept, exactly as cycling from it would.
func TestModelPickerEnterSelectsTheHighlightedModel(t *testing.T) {
	form := opencodeFormWith()
	form.effort = "high"

	next, _ := form.Update(enterKey())
	picker := next.(*modelPicker)

	picker.Update(keyMsg("gpt"))
	next, cmd := picker.Update(enterKey())
	if cmd != nil {
		t.Fatal("picking should not run a command")
	}

	if next != modal(form) {
		t.Fatalf("picking returned %T, want the form", next)
	}

	if form.model != "opencode/gpt-5" {
		t.Errorf("model = %q, want the picked opencode/gpt-5", form.model)
	}

	// gpt-5 takes no effort, so the high level set on the sonnet default has no
	// business riding along.
	if form.effort != "" {
		t.Errorf("effort = %q, want it dropped", form.effort)
	}
}

// A typed fragment nobody matches is taken verbatim, mirroring the branch
// picker: the catalog can be stale, and a real model must stay launchable.
func TestModelPickerEnterAcceptsAnUnknownTypedModel(t *testing.T) {
	form := opencodeFormWith()

	next, _ := form.Update(enterKey())
	picker := next.(*modelPicker)

	picker.Update(keyMsg("brand/new-model"))
	next, _ = picker.Update(enterKey())

	if next != modal(form) {
		t.Fatalf("picking returned %T, want the form", next)
	}

	if form.model != "brand/new-model" {
		t.Errorf("model = %q, want the typed value", form.model)
	}
}

// Esc leaves the form's choice alone.
func TestModelPickerEscKeepsTheCurrentModel(t *testing.T) {
	form := opencodeFormWith()
	before := form.model

	next, _ := form.Update(enterKey())
	picker := next.(*modelPicker)

	picker.Update(keyMsg("gemini"))
	next, _ = picker.Update(tea.KeyMsg{Type: tea.KeyEsc})

	if next != modal(form) {
		t.Fatalf("esc returned %T, want the form", next)
	}

	if form.model != before {
		t.Errorf("model = %q, want %q unchanged", form.model, before)
	}
}

// The form's current choice is highlighted when the box opens, so re-picking
// the model already on the mission is one enter away.
func TestModelPickerHighlightsTheCurrentModel(t *testing.T) {
	form := opencodeFormWith()
	form.model = "google/gemini-2.5-pro"

	next, _ := form.Update(enterKey())
	picker := next.(*modelPicker)

	matches := picker.matches()
	want := 3 // google/gemini-2.5-pro is the fourth option.
	if picker.cursor != want {
		t.Errorf("cursor = %d, want %d (%s)", picker.cursor, want, matches[want].Value)
	}

	next, _ = picker.Update(enterKey())
	if next != modal(form) {
		t.Fatalf("picking returned %T, want the form", next)
	}

	if form.model != "google/gemini-2.5-pro" {
		t.Errorf("model = %q, want the highlighted one kept", form.model)
	}
}

// A catalog the size of opencode's cannot fit on screen, so the picker says how
// many matches were left out and keeps typing narrows the list.
func TestModelPickerReportsWhatItLeavesOut(t *testing.T) {
	var options []mission.ModelOption
	for i := range maxModelChoices + 3 {
		options = append(options, mission.ModelOption{Value: fmt.Sprintf("opencode/model-%02d", i)})
	}

	picker := newModelPicker(mission.ToolOpencode, "", options, &missionForm{}, nil)

	out := picker.View(90, 40)
	if !strings.Contains(out, "… 3 more, keep typing") {
		t.Errorf("view should report the left-out matches:\n%s", out)
	}

	if len(picker.matches()) != len(options) {
		t.Errorf("matches = %d, want the whole catalog", len(picker.matches()))
	}
}

// optionValues pulls the values off a match list for comparison.
func optionValues(options []mission.ModelOption) []string {
	out := make([]string, 0, len(options))
	for _, opt := range options {
		out = append(out, opt.Value)
	}

	return out
}

// testApp returns a board wired to a client that cannot reach anything, which is
// all the reconnect path needs: it exercises the model, not the transport.
func testApp(t *testing.T) *App {
	t.Helper()

	// Port 9 is discard; nothing listens, so a stream attempt fails immediately
	// rather than hanging the test.
	return New(api.NewClient(api.Handle{Addr: "127.0.0.1:9", Token: "t"}), Options{})
}

// reconnectMsg used to fall through Update into the intent handlers, which dropped
// it. The backoff timer fired into the void and the board never reconnected: it
// simply kept rendering the last snapshot it had, with every card frozen in
// whatever lane it was in when the connection died.
func TestReconnectOpensAFreshStream(t *testing.T) {
	a := testApp(t)
	a.streamDown = true

	before := a.stream

	if _, cmd := a.Update(reconnectMsg{}); cmd == nil {
		t.Fatal("reconnectMsg produced no command; it is being dropped")
	}

	if a.stream == before {
		t.Errorf("stream = %d, want a new one after %d", a.stream, before)
	}
}

// A reconnect has to re-read daemon.json. The daemon binds an ephemeral port and
// mints a new token each start, so retrying only the address the board launched
// with can never reach a restarted daemon.
func TestReconnectPicksUpARestartedDaemon(t *testing.T) {
	root := t.TempDir()
	dirs := paths.Dirs{Data: root, State: root, Config: root}

	if err := api.WriteHandle(dirs.DaemonFile(), api.Handle{
		PID: os.Getpid(), Addr: "127.0.0.1:9", Token: "first",
	}); err != nil {
		t.Fatalf("WriteHandle: %v", err)
	}

	c, err := api.OpenClient(dirs)
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}

	a := New(c, Options{})
	a.streamDown = true

	// The daemon restarts: same file, new port, new token.
	if err := api.WriteHandle(dirs.DaemonFile(), api.Handle{
		PID: os.Getpid(), Addr: "127.0.0.1:10", Token: "second",
	}); err != nil {
		t.Fatalf("WriteHandle: %v", err)
	}

	a.Update(reconnectMsg{})

	if got := a.client.Handle(); got.Addr != "127.0.0.1:10" || got.Token != "second" {
		t.Errorf("handle = %s/%s, want 127.0.0.1:10/second", got.Addr, got.Token)
	}
}

// Only the stream the board is actually listening to may drive the retry clock.
// A reader a reconnect already replaced reports itself down as it unwinds, and
// acting on that would double the retry rate and undo the connection that
// replaced it.
func TestStreamDownIgnoresASupersededStream(t *testing.T) {
	cases := []struct {
		name string
		// stream is the generation the message claims to come from.
		stream      int
		wantDown    bool
		wantBackoff time.Duration
	}{
		{
			name:        "the live stream going down starts the retry clock",
			stream:      2,
			wantDown:    true,
			wantBackoff: time.Second,
		},
		{
			name:        "a replaced stream unwinding is old news",
			stream:      1,
			wantDown:    false,
			wantBackoff: 500 * time.Millisecond,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			a.stream = 2

			a.Update(streamDownMsg{Stream: tc.stream, Err: errors.New("connection refused")})

			if a.streamDown != tc.wantDown {
				t.Errorf("streamDown = %v, want %v", a.streamDown, tc.wantDown)
			}

			if a.reconnectIn != tc.wantBackoff {
				t.Errorf("reconnectIn = %v, want %v", a.reconnectIn, tc.wantBackoff)
			}
		})
	}
}

// Every relative timestamp on a disconnected board keeps ticking, so a board that
// has stopped receiving looks exactly like one where nothing is happening. How long
// it has been out is the only thing that tells the two apart.
func TestHeaderReportsHowLongTheStreamHasBeenDown(t *testing.T) {
	cases := []struct {
		name      string
		down      bool
		downFor   time.Duration
		wantEmpty bool
		want      string
	}{
		{name: "a live stream says nothing", down: false, wantEmpty: true},
		{name: "a blip is not worth a number", down: true, downFor: 3 * time.Second, want: "reconnecting"},
		{name: "a long outage is reported", down: true, downFor: 3 * time.Minute, want: "reconnecting 3m"},
		{name: "so is a very long one", down: true, downFor: 26 * time.Hour, want: "reconnecting 1d"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			a.streamDown = tc.down

			if tc.down {
				a.downSince = time.Now().Add(-tc.downFor)
			}

			status := a.status()

			if tc.wantEmpty {
				if strings.Contains(status, "reconnecting") {
					t.Errorf("status = %q, want no reconnecting marker", status)
				}

				return
			}

			if !strings.Contains(status, tc.want) {
				t.Errorf("status = %q, want it to contain %q", status, tc.want)
			}
		})
	}
}

func TestFormatUSD(t *testing.T) {
	cases := []struct {
		name string
		usd  float64
		want string
	}{
		{name: "cents", usd: 0.42, want: "$0.42"},
		{name: "dollars keep their cents", usd: 1.234, want: "$1.23"},
		{name: "tens drop to one decimal", usd: 12.44, want: "$12.4"},
		{name: "hundreds drop the decimals", usd: 134.6, want: "$135"},
		{name: "a fraction of a cent is not rounded away to nothing", usd: 0.004, want: "<$0.01"},
		{name: "zero", usd: 0, want: "<$0.01"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatUSD(tc.usd); got != tc.want {
				t.Fatalf("formatUSD(%v) = %q, want %q", tc.usd, got, tc.want)
			}
		})
	}
}

func TestRenderCardShowsCost(t *testing.T) {
	cases := []struct {
		name  string
		usage mission.Usage
		want  string
		// absent, when set, must not appear.
		absent string
	}{
		{
			name: "a measured mission carries its total",
			usage: mission.Usage{
				PerModel: map[string]mission.ModelTokens{"claude-opus-5": {Output: 1000}},
				USD:      1.23,
			},
			want: "$1.23",
		},
		{
			name: "an incomplete total says so",
			usage: mission.Usage{
				PerModel: map[string]mission.ModelTokens{"claude-opus-5": {Output: 1000}},
				USD:      1.23,
				Unpriced: true,
			},
			want: "$1.23+",
		},
		{
			name:   "an unmeasured mission carries no cost segment at all",
			usage:  mission.Usage{},
			absent: "$",
		},
		{
			name: "a measured mission with no tokens yet carries none either",
			usage: mission.Usage{
				PerModel: map[string]mission.ModelTokens{"claude-opus-5": {}},
			},
			absent: "$",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ms := testMission("ms_1", "mission", "op_1", mission.StatusActive)
			ms.Usage = tc.usage

			out := renderCard(ms, testOperation("op_1", "T", 0), "", 50, false)

			if tc.want != "" && !strings.Contains(out, tc.want) {
				t.Errorf("card should show %q:\n%s", tc.want, out)
			}

			if tc.absent != "" && strings.Contains(out, tc.absent) {
				t.Errorf("card should not contain %q:\n%s", tc.absent, out)
			}
		})
	}
}

// The meta line is truncated to the card's width, so cost is placed ahead of
// the model that explains it and the details that can be recovered by opening
// the mission.
//
// The width tested is the narrowest a lane is ever actually dealt: a board
// below focusModeBelow shows a single lane spanning the whole terminal, so the
// tightest a card gets in practice is one of five lanes sharing that threshold.
// MinCardWidth is a floor for a terminal narrower than the card, where the meta
// line has room for the agent and nothing else, and the assertion there is only
// that the card stays inside its column.
func TestRenderCardKeepsCostOnANarrowCard(t *testing.T) {
	ms := testMission("ms_1", "mission", "op_1", mission.StatusActive)
	ms.PlanMode = true
	ms.Badges = []mission.Badge{{Kind: mission.BadgeStale, Detail: "idle"}}
	// The model shares this line and is the segment cost has to outrank, so it
	// is set here rather than left out of the case that tests the ordering.
	ms.Model, ms.Effort = "opus", "high"
	ms.Usage = mission.Usage{
		PerModel: map[string]mission.ModelTokens{"claude-opus-5": {Output: 1000}},
		USD:      1.23,
	}

	var narrowest int

	for _, w := range computeLayout(focusModeBelow, 40, true, 0, false).Widths {
		if w > 0 && (narrowest == 0 || w < narrowest) {
			narrowest = w
		}
	}

	out := renderCard(ms, testOperation("op_1", "T", 0), "", narrowest, false)
	if !strings.Contains(out, "$1.23") {
		t.Errorf("cost should survive truncation at %d columns:\n%s", narrowest, out)
	}

	for _, width := range []int{MinCardWidth, narrowest} {
		out := renderCard(ms, testOperation("op_1", "T", 0), "", width, false)

		for i, line := range strings.Split(out, "\n") {
			if got := lipgloss.Width(line); got > width {
				t.Errorf("width %d: line %d is %d wide: %q", width, i, got, line)
			}
		}
	}
}

func TestMissionFormWarnsAboutAnExhaustedAgent(t *testing.T) {
	now := time.Date(2026, 9, 5, 16, 0, 0, 0, time.UTC)
	operations := []mission.Operation{testOperation("op_1", "T", 0)}

	cases := []struct {
		name   string
		tool   mission.Tool
		limits []mission.Limit
		want   bool
	}{
		{
			name: "the selected agent is out of window",
			tool: mission.ToolClaude,
			limits: []mission.Limit{{
				Tool:     mission.ToolClaude,
				Kind:     "five_hour",
				ResetsAt: now.Add(time.Hour),
			}},
			want: true,
		},
		{
			name: "a window that has already reopened is not worth mentioning",
			tool: mission.ToolClaude,
			limits: []mission.Limit{{
				Tool:     mission.ToolClaude,
				Kind:     "five_hour",
				ResetsAt: now.Add(-time.Hour),
			}},
		},
		{
			name: "another agent's limit says nothing about this one",
			tool: mission.ToolCodex,
			limits: []mission.Limit{{
				Tool:     mission.ToolClaude,
				Kind:     "five_hour",
				ResetsAt: now.Add(time.Hour),
			}},
		},
		{name: "no limits at all", tool: mission.ToolClaude},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := newMissionForm(
				mission.Mission{Tool: tc.tool}, operations, "op_1", Options{}, tc.limits, now,
			)

			out := form.View(90, 40)
			if got := strings.Contains(out, "limit hit"); got != tc.want {
				t.Fatalf("warning shown = %v, want %v:\n%s", got, tc.want, out)
			}
		})
	}
}

// Cycling the agent must re-decide the warning, since the point of it is to
// help the human pick a different one.
func TestMissionFormWarningFollowsTheSelectedAgent(t *testing.T) {
	now := time.Date(2026, 9, 5, 16, 0, 0, 0, time.UTC)
	limits := []mission.Limit{
		{Tool: mission.ToolClaude, Kind: "five_hour", ResetsAt: now.Add(time.Hour)},
	}

	form := newMissionForm(
		mission.Mission{Tool: mission.ToolClaude},
		[]mission.Operation{testOperation("op_1", "T", 0)},
		"op_1", Options{}, limits, now,
	)

	if !strings.Contains(form.View(90, 40), "limit hit") {
		t.Fatal("claude should start out warned about")
	}

	form.tool = form.tool.Next()

	if strings.Contains(form.View(90, 40), "limit hit") {
		t.Fatal("cycling to an unaffected agent should clear the warning")
	}
}

func TestFormatTokens(t *testing.T) {
	cases := []struct {
		name   string
		tokens int64
		want   string
	}{
		{name: "a handful", tokens: 512, want: "512"},
		{name: "thousands", tokens: 1500, want: "1.5k"},
		{name: "tens of thousands", tokens: 42_000, want: "42k"},
		{name: "millions", tokens: 1_250_000, want: "1.2M"},
		{name: "tens of millions", tokens: 14_500_000, want: "14M"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatTokens(tc.tokens); got != tc.want {
				t.Fatalf("formatTokens(%d) = %q, want %q", tc.tokens, got, tc.want)
			}
		})
	}
}

// A card for an agent q ships no rates for reports the count rather than a
// dollar floor of zero, which would be true and useless.
func TestRenderCardFallsBackToTokensWhenNothingIsPriced(t *testing.T) {
	cases := []struct {
		name  string
		usage mission.Usage
		want  string
	}{
		{
			name: "nothing priced",
			usage: mission.Usage{
				PerModel: map[string]mission.ModelTokens{"gpt-whatever": {Input: 1_000_000, Output: 250_000}},
				Unpriced: true,
			},
			want: "1.2M",
		},
		{
			name: "partly priced still reads as money",
			usage: mission.Usage{
				PerModel: map[string]mission.ModelTokens{
					"claude-opus-5": {Output: 1_000_000},
					"gpt-whatever":  {Output: 1_000_000},
				},
				USD:      25,
				Unpriced: true,
			},
			want: "$25.0+",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ms := testMission("ms_1", "mission", "op_1", mission.StatusActive)
			ms.Usage = tc.usage

			out := renderCard(ms, testOperation("op_1", "T", 0), "", 50, false)
			if !strings.Contains(out, tc.want) {
				t.Errorf("card should show %q:\n%s", tc.want, out)
			}
		})
	}
}

// ctrlG is the key message bubbletea delivers for the base branch popup.
func ctrlG() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyCtrlG} }

// branchFormWith returns a mission form whose operation owns opRepos and whose
// additional repo field has already completed to /dev/mac.
func branchFormWith(opRepos []mission.Repo) *missionForm {
	operation := testOperation("op_1", "Misc", 0)
	operation.Repos = opRepos

	form := newMissionForm(mission.Mission{}, []mission.Operation{operation}, "op_1", Options{}, nil, time.Time{})
	form.name.SetValue("small mission")
	form.prompt.SetValue("do it")
	form.repos.repoRoots = []string{"/dev"}
	form.repos.findRepos = func(fragment string) []git.Candidate {
		return git.Match([]git.Candidate{{Path: "/dev/mac", Name: "mac", Rel: "mac"}}, fragment)
	}

	return form
}

// The popup has to offer the repos the mission inherits from its operation as
// well as the ones it adds itself, since a base branch is just as meaningful for
// either.
func TestBranchModalListsInheritedAndAdditionalRepos(t *testing.T) {
	form := branchFormWith([]mission.Repo{{Name: "q", Path: "/dev/q"}})
	form.repos.SetValue("/dev/mac")

	next, cmd := form.Update(ctrlG())

	branches, ok := next.(*branchModal)
	if !ok {
		t.Fatalf("ctrl+g opened %T, want the branch modal", next)
	}

	var names []string
	for _, repo := range branches.repos {
		names = append(names, repo.Name)
	}

	if !slices.Equal(names, []string{"q", "mac"}) {
		t.Fatalf("repos = %q, want the operation's q and the mission's mac", names)
	}

	if cmd == nil {
		t.Error("opening the modal should warm the branch lists")
	}
}

// Typing filters, enter takes the highlighted branch, and the choice has to
// survive the two modals closing and reach the daemon.
func TestBranchPickerChoiceReachesSubmit(t *testing.T) {
	form := branchFormWith([]mission.Repo{{Name: "q", Path: "/dev/q"}})

	next, _ := form.Update(ctrlG())
	branches := next.(*branchModal)
	branches.setBranches("q", []string{"main", "feat/login", "feat/logout"})

	next, _ = branches.Update(enterKey())

	picker, ok := next.(*branchPicker)
	if !ok {
		t.Fatalf("enter opened %T, want the branch picker", next)
	}

	for _, key := range []tea.KeyMsg{keyMsg("l"), keyMsg("o"), keyMsg("g")} {
		next, _ = picker.Update(key)
	}

	if got := picker.matches(); !slices.Equal(got, []string{"feat/login", "feat/logout"}) {
		t.Fatalf("matches = %q, want the two feat branches", got)
	}

	next, _ = picker.Update(tea.KeyMsg{Type: tea.KeyDown})
	next, _ = picker.Update(enterKey())

	if next != modal(branches) {
		t.Fatalf("picking returned %T, want the branch modal", next)
	}

	back, _ := branches.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if back != modal(form) {
		t.Fatalf("esc returned %T, want the mission form", back)
	}

	_, cmd := form.submit(false)
	if cmd == nil {
		t.Fatal("expected the form to submit")
	}

	msg, ok := cmd().(submitMissionMsg)
	if !ok {
		t.Fatalf("got %T, want submitMissionMsg", cmd())
	}

	if msg.BaseBranches["q"] != "feat/logout" {
		t.Fatalf("BaseBranches = %v, want q on feat/logout", msg.BaseBranches)
	}

	if !strings.Contains(form.branchSummaryRow(), "q=feat/logout") {
		t.Errorf("form does not show the choice: %q", form.branchSummaryRow())
	}
}

// The list is only as complete as what origin has been asked for, so a branch
// pushed a moment ago must still be usable by typing its name.
func TestBranchPickerAcceptsATypedBranch(t *testing.T) {
	cases := []struct {
		name  string
		typed string
		want  string
		// gone is true when the repo should end up with no override at all.
		gone bool
	}{
		{name: "a branch the picker has never heard of", typed: "brand/new", want: "brand/new"},
		{name: "surrounding space is trimmed", typed: " brand/new ", want: "brand/new"},
		{name: "an empty box clears the override", typed: "", gone: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			form := branchFormWith([]mission.Repo{{Name: "q", Path: "/dev/q"}})

			next, _ := form.Update(ctrlG())
			branches := next.(*branchModal)
			branches.chosen["q"] = "stale"

			picker := newBranchPicker(branches.repos[0], "", nil, branches)
			picker.query.SetValue(tc.typed)
			picker.Update(enterKey())

			got, ok := branches.chosen["q"]
			switch {
			case tc.gone && ok:
				t.Fatalf("chosen = %q, want the override cleared", got)
			case !tc.gone && got != tc.want:
				t.Fatalf("chosen = %q, want %q", got, tc.want)
			}
		})
	}
}

// A mission's worktrees exist by the time it launches, so the popup must refuse
// rather than collect a choice that could never be applied.
func TestBranchModalRefusedAfterLaunch(t *testing.T) {
	ms := testMission("ms_1", "running", "op_1", mission.StatusActive)

	operation := testOperation("op_1", "Misc", 0)
	operation.Repos = []mission.Repo{{Name: "q", Path: "/dev/q"}}

	form := newMissionForm(ms, []mission.Operation{operation}, "op_1", Options{}, nil, time.Time{})

	next, _ := form.Update(ctrlG())
	if next != modal(form) {
		t.Fatalf("ctrl+g opened %T on a launched mission", next)
	}

	if !strings.Contains(form.err, "fixed once it launches") {
		t.Errorf("form does not explain the refusal: %q", form.err)
	}
}

// An answer that arrives while someone is already typing has to land in the box
// in front of them, not only in the list they will come back to.
func TestApplyBranchesReachesTheOpenPicker(t *testing.T) {
	form := branchFormWith([]mission.Repo{{Name: "q", Path: "/dev/q"}})

	next, _ := form.Update(ctrlG())
	branches := next.(*branchModal)

	next, _ = branches.Update(enterKey())
	picker := next.(*branchPicker)

	app := &App{modal: picker}
	app.applyBranches(branchesMsg{Repo: "q", Branches: []string{"main", "feat/x"}})

	if got := picker.matches(); !slices.Equal(got, []string{"feat/x", "main"}) {
		t.Errorf("picker matches = %q, want both branches", got)
	}

	if got := branches.branches["q"]; !slices.Equal(got, []string{"main", "feat/x"}) {
		t.Errorf("modal behind the picker = %q, want both branches", got)
	}
}

// Opening the picker for a repo that already has a base branch must show every
// branch with that one highlighted, not filter the list down to it: the box is a
// query, so seeding it would hide the alternatives behind a fragment the user
// then has to delete before they can type.
func TestBranchPickerOpensUnfilteredOnTheCurrentChoice(t *testing.T) {
	form := branchFormWith([]mission.Repo{{Name: "q", Path: "/dev/q"}})

	next, _ := form.Update(ctrlG())
	branches := next.(*branchModal)
	branches.chosen["q"] = "feat/logout"
	branches.setBranches("q", []string{"main", "feat/login", "feat/logout"})

	next, _ = branches.Update(enterKey())
	picker := next.(*branchPicker)

	if picker.query.Value() != "" {
		t.Errorf("picker opened with query %q, want an empty box", picker.query.Value())
	}

	if got := picker.matches(); !slices.Equal(got, []string{"feat/login", "feat/logout", "main"}) {
		t.Fatalf("matches = %q, want every branch", got)
	}

	// Enter without typing keeps what was already chosen.
	picker.Update(enterKey())

	if branches.chosen["q"] != "feat/logout" {
		t.Errorf("chosen = %q, want the existing choice kept", branches.chosen["q"])
	}
}

// The list arrives after the box opens, so the highlight has to find the existing
// choice then rather than only at construction.
func TestBranchPickerHighlightsTheChoiceWhenBranchesArriveLate(t *testing.T) {
	form := branchFormWith([]mission.Repo{{Name: "q", Path: "/dev/q"}})

	next, _ := form.Update(ctrlG())
	branches := next.(*branchModal)
	branches.chosen["q"] = "main"

	next, _ = branches.Update(enterKey())
	picker := next.(*branchPicker)

	app := &App{modal: picker}
	app.applyBranches(branchesMsg{Repo: "q", Branches: []string{"feat/login", "main"}})

	picker.Update(enterKey())

	if branches.chosen["q"] != "main" {
		t.Errorf("chosen = %q, want main highlighted when the list landed", branches.chosen["q"])
	}
}

func TestCodexCostDisplaysDollarsWithDefaultPricing(t *testing.T) {
	ms := mission.Mission{Tool: mission.ToolCodex, Usage: usage.DefaultPricing().Value(
		map[string]mission.ModelTokens{"gpt-5.6-sol": {Input: 500000, CacheRead: 500000, Output: 100000}},
	)}
	if got := missionCost(ms); got != "$4.20" {
		t.Fatalf("cost = %q, want $4.20", got)
	}
}

func mouseClickMsg(x, y int) tea.MouseMsg {
	return tea.MouseMsg{
		X:      x,
		Y:      y,
		Action: tea.MouseActionPress,
		Button: tea.MouseButtonLeft,
	}
}

func mouseWheelMsg(x, y int, up bool) tea.MouseMsg {
	btn := tea.MouseButtonWheelDown
	if up {
		btn = tea.MouseButtonWheelUp
	}

	return tea.MouseMsg{
		X:      x,
		Y:      y,
		Action: tea.MouseActionPress,
		Button: btn,
	}
}

func TestBoardClickCardShiftsFocus(t *testing.T) {
	ops := []mission.Operation{testOperation("op_1", "API", 0)}
	missions := []mission.Mission{
		testMission("ms_0_0", "briefing 1", "op_1", mission.StatusBriefing),
		testMission("ms_1_0", "active 1", "op_1", mission.StatusActive),
		testMission("ms_1_1", "active 2", "op_1", mission.StatusActive),
		testMission("ms_3_0", "debrief 1", "op_1", mission.StatusDebrief),
	}
	board := boardWith(ops, missions)

	// Board starts on lane 0
	if board.lane != 0 {
		t.Fatalf("initial lane = %d, want 0", board.lane)
	}

	// Click on active lane (lane 1), second card
	// Active lane spans [47, 93) at width 200
	board.HandleMouse(mouseClickMsg(60, 1+cardHeight()), 60, 1+cardHeight())
	if board.lane != 1 {
		t.Errorf("lane = %d, want 1", board.lane)
	}
	if board.cursor[1] != 1 {
		t.Errorf("cursor[1] = %d, want 1", board.cursor[1])
	}

	// Click on active lane (lane 1), first card (y=1)
	board.HandleMouse(mouseClickMsg(60, 1), 60, 1)
	if board.lane != 1 {
		t.Errorf("lane = %d, want 1", board.lane)
	}
	if board.cursor[1] != 0 {
		t.Errorf("cursor[1] = %d, want 0", board.cursor[1])
	}

	// Click on debrief lane (lane 3), first card (y=1)
	// Debrief lane spans [140, 185)
	board.HandleMouse(mouseClickMsg(150, 1), 150, 1)
	if board.lane != 3 {
		t.Errorf("lane = %d, want 3", board.lane)
	}
	if board.cursor[3] != 0 {
		t.Errorf("cursor[3] = %d, want 0", board.cursor[3])
	}

	// Click on briefing lane (lane 0), first card (y=1)
	board.HandleMouse(mouseClickMsg(10, 1), 10, 1)
	if board.lane != 0 {
		t.Errorf("lane = %d, want 0", board.lane)
	}
	if board.cursor[0] != 0 {
		t.Errorf("cursor[0] = %d, want 0", board.cursor[0])
	}
}

func TestBoardClickLaneHeaderShiftsFocus(t *testing.T) {
	board := boardWith(nil, nil)

	// Lane 2 (Awaiting Orders) header is at x=100, y=0
	board.HandleMouse(mouseClickMsg(100, 0), 100, 0)
	if board.lane != 2 {
		t.Errorf("lane = %d, want 2", board.lane)
	}

	// Lane 1 header at x=60, y=0
	board.HandleMouse(mouseClickMsg(60, 0), 60, 0)
	if board.lane != 1 {
		t.Errorf("lane = %d, want 1", board.lane)
	}
}

func TestBoardClickCollapsedDoneExpandsAndFocuses(t *testing.T) {
	ops := []mission.Operation{testOperation("op_1", "API", 0)}
	missions := []mission.Mission{
		testMission("ms_done_1", "done 1", "op_1", mission.StatusClosed),
		testMission("ms_done_2", "done 2", "op_1", mission.StatusClosed),
	}
	board := boardWith(ops, missions)

	if board.doneExpanded {
		t.Fatal("doneExpanded should start false")
	}

	// Click on collapsed done lane (x=190, y=2 for second item)
	board.HandleMouse(mouseClickMsg(190, 2), 190, 2)
	if board.lane != 4 {
		t.Errorf("lane = %d, want 4 (Done)", board.lane)
	}
	if !board.doneExpanded {
		t.Errorf("doneExpanded = false, want true after click")
	}
	if board.cursor[4] != 1 {
		t.Errorf("cursor[4] = %d, want 1 (second item)", board.cursor[4])
	}
}

func TestBoardClickScrolledLaneCalculatesIndex(t *testing.T) {
	ops := []mission.Operation{testOperation("op_1", "API", 0)}
	missions := []mission.Mission{
		testMission("ms_0", "card 0", "op_1", mission.StatusBriefing),
		testMission("ms_1", "card 1", "op_1", mission.StatusBriefing),
		testMission("ms_2", "card 2", "op_1", mission.StatusBriefing),
		testMission("ms_3", "card 3", "op_1", mission.StatusBriefing),
		testMission("ms_4", "card 4", "op_1", mission.StatusBriefing),
	}
	board := boardWith(ops, missions)
	board.scroll[0] = 2 // Scrolled so card 2 is at visible index 0

	// Click on card 0 of visible area (y=1)
	board.HandleMouse(mouseClickMsg(10, 1), 10, 1)
	if board.cursor[0] != 2 {
		t.Errorf("cursor[0] = %d, want 2", board.cursor[0])
	}

	// Click on card 1 of visible area
	board.HandleMouse(mouseClickMsg(10, 1+cardHeight()), 10, 1+cardHeight())
	if board.cursor[0] != 3 {
		t.Errorf("cursor[0] = %d, want 3", board.cursor[0])
	}
}

func TestBoardDoubleClickCardOpensDebrief(t *testing.T) {
	started := time.Now()
	ms := testMission("ms_1", "launched", "op_1", mission.StatusDebrief)
	ms.StartedAt = &started

	board := boardWith([]mission.Operation{testOperation("op_1", "API", 0)}, []mission.Mission{ms})

	// First click: shifts focus
	cmd1 := board.HandleMouse(mouseClickMsg(150, 1), 150, 1)
	if cmd1 != nil {
		t.Errorf("single click produced unexpected command %v", cmd1)
	}
	if board.lane != 3 || board.cursor[3] != 0 {
		t.Fatalf("first click focus: lane=%d cursor=%d, want lane=3 cursor=0", board.lane, board.cursor[3])
	}

	// Immediate second click on the same card: triggers openDebrief
	cmd2 := board.HandleMouse(mouseClickMsg(150, 1), 150, 1)
	if cmd2 == nil {
		t.Fatal("double click expected a command, got nil")
	}
	if _, ok := cmd2().(openDebriefMsg); !ok {
		t.Errorf("got %T, want openDebriefMsg", cmd2())
	}
}

func TestBoardMouseWheelScrolling(t *testing.T) {
	ops := []mission.Operation{testOperation("op_1", "API", 0)}
	missions := []mission.Mission{
		testMission("ms_0", "card 0", "op_1", mission.StatusBriefing),
		testMission("ms_1", "card 1", "op_1", mission.StatusBriefing),
		testMission("ms_2", "card 2", "op_1", mission.StatusBriefing),
	}
	board := boardWith(ops, missions)

	// Wheel down over lane 0
	board.HandleMouse(mouseWheelMsg(10, 10, false), 10, 10)
	if board.cursor[0] != 1 {
		t.Errorf("after wheel down cursor = %d, want 1", board.cursor[0])
	}

	board.HandleMouse(mouseWheelMsg(10, 10, false), 10, 10)
	if board.cursor[0] != 2 {
		t.Errorf("after second wheel down cursor = %d, want 2", board.cursor[0])
	}

	// Wheel up
	board.HandleMouse(mouseWheelMsg(10, 10, true), 10, 10)
	if board.cursor[0] != 1 {
		t.Errorf("after wheel up cursor = %d, want 1", board.cursor[0])
	}
}

func TestBoardFocusModeMouse(t *testing.T) {
	ops := []mission.Operation{testOperation("op_1", "API", 0)}
	missions := []mission.Mission{
		testMission("ms_0", "b1", "op_1", mission.StatusBriefing),
		testMission("ms_1", "b2", "op_1", mission.StatusBriefing),
	}
	board := NewBoard()
	board.SetSize(80, 30) // Narrow -> focus mode
	board.SetSnapshot(mission.Snapshot{Operations: ops, Missions: missions})

	// Click right arrow in header (x=78, y=0)
	board.HandleMouse(mouseClickMsg(78, 0), 78, 0)
	if board.lane != 1 {
		t.Errorf("after clicking next lane arrow, lane = %d, want 1", board.lane)
	}

	// Click left arrow in header (x=1, y=0)
	board.HandleMouse(mouseClickMsg(1, 0), 1, 0)
	if board.lane != 0 {
		t.Errorf("after clicking prev lane arrow, lane = %d, want 0", board.lane)
	}

	// Click second card in focus mode
	board.HandleMouse(mouseClickMsg(20, 1+cardHeight()), 20, 1+cardHeight())
	if board.cursor[0] != 1 {
		t.Errorf("cursor[0] = %d, want 1", board.cursor[0])
	}
}

func TestAppHeaderMouseClickSwitchesTabs(t *testing.T) {
	app := &App{
		board:      NewBoard(),
		operations: NewOperations(),
		active:     tabBoard,
		width:      100,
		height:     30,
	}

	// Click on "Operations" tab at row 0 (x=14)
	app.handleMouse(mouseClickMsg(14, 0))
	if app.active != tabOperations {
		t.Errorf("active = %v, want tabOperations", app.active)
	}

	// Click on "Board" tab at row 0 (x=4)
	app.handleMouse(mouseClickMsg(4, 0))
	if app.active != tabBoard {
		t.Errorf("active = %v, want tabBoard", app.active)
	}
}

func TestAppDismissHelpModalOnMouseClick(t *testing.T) {
	app := &App{
		board:      NewBoard(),
		operations: NewOperations(),
		modal:      newHelp("help text"),
		width:      100,
		height:     30,
	}

	app.handleMouse(mouseClickMsg(50, 15))
	if app.modal != nil {
		t.Errorf("modal = %v, want nil after click", app.modal)
	}
}

func TestOperationsMouseClickSelectsOperation(t *testing.T) {
	ops := []mission.Operation{
		testOperation("op_1", "Op 1", 0),
		testOperation("op_2", "Op 2", 1),
		testOperation("op_3", "Op 3", 2),
	}
	operations := NewOperations()
	operations.SetSize(100, 30)
	operations.SetSnapshot(mission.Snapshot{Operations: ops})

	if operations.cursor != 0 {
		t.Fatalf("initial cursor = %d, want 0", operations.cursor)
	}

	// Click row 2 (y=2 -> operation index 1)
	operations.HandleMouse(mouseClickMsg(10, 2), 10, 2)
	if operations.cursor != 1 {
		t.Errorf("cursor = %d, want 1", operations.cursor)
	}

	// Wheel down
	operations.HandleMouse(mouseWheelMsg(10, 10, false), 10, 10)
	if operations.cursor != 2 {
		t.Errorf("after wheel down cursor = %d, want 2", operations.cursor)
	}

	// Wheel up
	operations.HandleMouse(mouseWheelMsg(10, 10, true), 10, 10)
	if operations.cursor != 1 {
		t.Errorf("after wheel up cursor = %d, want 1", operations.cursor)
	}
}

// A card for a mission on the other machine looks like any other, and opening
// it does something different. The host has to be on it.
func TestRenderCardNamesTheHostAMissionRunsOn(t *testing.T) {
	ms := testMission("ms_1", "mission", "op_1", mission.StatusActive)

	remote := renderCard(ms, testOperation("op_1", "T", 0), "mini", 50, false)
	if !strings.Contains(remote, "@mini") {
		t.Errorf("card should name the host:\n%s", remote)
	}

	if local := renderCard(ms, testOperation("op_1", "T", 0), "", 50, false); strings.Contains(local, "@") {
		t.Errorf("a local mission's card should name no host:\n%s", local)
	}
}

func TestBoardNamesThePeerOnlyForItsMissions(t *testing.T) {
	started := time.Now()

	onPeer := testMission("ms_peer", "on the mini", "op_1", mission.StatusActive)
	onPeer.StartedAt = &started
	onPeer.Lease = mission.Lease{Holder: "h_bbbbbbbbbbbb", Epoch: 2}

	here := testMission("ms_here", "on the laptop", "op_1", mission.StatusActive)
	here.StartedAt = &started
	here.Lease = mission.Lease{Holder: "h_aaaaaaaaaaaa", Epoch: 1}

	pinned := testMission("ms_pinned", "pinned to the mini", "op_1", mission.StatusBriefing)
	pinned.Pin = "h_bbbbbbbbbbbb"

	board := boardWith([]mission.Operation{testOperation("op_1", "T", 0)}, []mission.Mission{onPeer, here, pinned})
	board.snapshot.Self = mission.HostInfo{ID: "h_aaaaaaaaaaaa", Name: "laptop"}
	board.snapshot.Peer = &mission.Peer{HostInfo: mission.HostInfo{ID: "h_bbbbbbbbbbbb", Name: "mini"}}

	for name, want := range map[string]string{"ms_peer": "mini", "ms_here": "", "ms_pinned": "mini" + pinnedMark} {
		ms, _ := board.snapshot.Mission(mission.MissionID(name))

		if got := board.hostOf(ms); got != want {
			t.Errorf("hostOf(%s) = %q, want %q", name, got, want)
		}
	}
}

// A link that has dropped must not look like a quiet one: the cards for the
// other machine's missions freeze exactly as they were.
func TestHeaderShowsWhetherThePairingIsUp(t *testing.T) {
	peer := mission.HostInfo{ID: "h_bbbbbbbbbbbb", Name: "mini"}

	app := &App{}
	if got := app.linkLabel(); got != "" {
		t.Errorf("an unpaired q shows %q, want nothing", got)
	}

	app.remote = api.RemoteStatus{Role: mission.RolePrimary, Peer: &peer, LastSyncAt: time.Now()}
	if got := app.linkLabel(); !strings.Contains(got, "mini") || strings.Contains(got, "offline") {
		t.Errorf("a live link shows %q", got)
	}

	app.remote.Error = "connection timed out"
	app.remote.LastSyncAt = time.Now().Add(-10 * time.Minute)
	app.remote.Pending = 1

	if got := app.linkLabel(); !strings.Contains(got, "offline") || !strings.Contains(got, "1 pending") {
		t.Errorf("a dropped link shows %q, want it to say so and count what is waiting", got)
	}
}

// Planning shows its effective model, including when implementation shares it.
func TestPlanModelLine(t *testing.T) {
	cases := []struct {
		name string
		ms   mission.Mission
		want string
	}{
		{name: "no planning model", ms: mission.Mission{PlanMode: true, Model: "opus"}, want: "plan: opus"},
		{
			name: "the same pair",
			ms:   mission.Mission{PlanMode: true, Model: "opus", Effort: "low", PlanModel: "opus", PlanEffort: "low"},
			want: "plan: opus/low",
		},
		{
			name: "another model",
			ms:   mission.Mission{PlanMode: true, Model: "opus", PlanModel: "fable"},
			want: "plan: fable",
		},
		{
			name: "another model and effort",
			ms:   mission.Mission{PlanMode: true, Model: "opus", Effort: "low", PlanModel: "fable", PlanEffort: "high"},
			want: "plan: fable/high",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := modelLine(tc.ms, mission.PhasePlan, 80); got != tc.want {
				t.Errorf("modelLine() = %q, want %q", got, tc.want)
			}
		})
	}
}

// On a running mission the plan key approves the plan, since by then the flag
// itself is fixed. Approval restarts the session, so it is confirmed first.
func TestPlanKeyOnALaunchedMission(t *testing.T) {
	started := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

	cases := []struct {
		name        string
		mutate      func(*mission.Mission)
		wantConfirm bool
		wantInBody  string
	}{
		{
			name:        "planning with a plan on the table",
			mutate:      func(ms *mission.Mission) { ms.PlanPending = true },
			wantConfirm: true,
			wantInBody:  "restarts out of plan mode on opus/low",
		},
		{
			name:        "planning with no plan seen yet says so",
			mutate:      func(*mission.Mission) {},
			wantConfirm: true,
			wantInBody:  "has not seen a finished plan",
		},
		{
			name:   "an agent that has to be approved in its own dialog",
			mutate: func(ms *mission.Mission) { ms.Tool = mission.ToolOpencode; ms.PlanPending = true },
		},
		{
			name:   "already implementing",
			mutate: func(ms *mission.Mission) { ms.PlanApproved = true },
		},
		{
			name:   "never planned",
			mutate: func(ms *mission.Mission) { ms.PlanMode = false },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := testApp(t)

			ms := testMission("ms_1", "mission", "op_1", mission.StatusDebrief)
			ms.StartedAt = &started
			ms.PlanMode = true
			ms.Model, ms.Effort = "opus", "low"
			tc.mutate(&ms)

			app.handleTogglePlan(ms)

			confirm, ok := app.modal.(*confirmModal)
			if ok != tc.wantConfirm {
				t.Fatalf("confirm shown = %v, want %v", ok, tc.wantConfirm)
			}

			if ok && !strings.Contains(confirm.body, tc.wantInBody) {
				t.Errorf("body = %q, want it to contain %q", confirm.body, tc.wantInBody)
			}
		})
	}
}

func TestCardSeparatesPhaseModelsFromCost(t *testing.T) {
	ms := testMission("ms_1", "courier troubleshoot", "op_1", mission.StatusActive)
	ms.Tool, ms.PlanMode = mission.ToolCodex, true
	ms.Model, ms.Effort = "gpt-6.1-sol", "low"
	ms.PlanModel, ms.PlanEffort = "gpt-6-astra", "medium"
	ms.Usage = mission.Usage{USD: 1.25, PerModel: map[string]mission.ModelTokens{"gpt-6-astra": {Output: 10}}}
	out := renderCard(ms, testOperation("op_1", "T", 0), "mini", 40, false)
	for _, want := range []string{"$1.25", "@mini", "plan: gpt-6-astra/medium", "implement: gpt-6.1-sol/low"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if got := lipgloss.Height(out); got != cardHeight() {
		t.Errorf("height=%d layout=%d", got, cardHeight())
	}
}

func TestCardShowsEachPhaseCost(t *testing.T) {
	models := map[string]mission.ModelTokens{"claude-opus-5": {Output: 1000}}
	split := mission.Usage{
		PerModel: models, USD: 4.1,
		Phases: map[mission.Phase]mission.Usage{
			mission.PhasePlan:      {PerModel: models, USD: 1.05},
			mission.PhaseImplement: {PerModel: models, USD: 3.05, Unpriced: true},
		},
	}
	unsplit := split
	unsplit.Phases = nil

	cases := []struct {
		name      string
		planMode  bool
		usage     mission.Usage
		wantLines []string
		absent    []string
	}{
		{
			name:      "a split is shown on each phase's line",
			planMode:  true,
			usage:     split,
			wantLines: []string{"plan: opus/high · $1.05", "implement: sonnet · $3.05+"},
		},
		{
			name:     "no split leaves only the total",
			planMode: true,
			usage:    unsplit,
			absent:   []string{"$1.05", "$3.05", "high · ", "sonnet · "},
		},
		{
			name:   "a mission that never plans does not repeat its total",
			usage:  split,
			absent: []string{"sonnet · "},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ms := testMission("ms_1", "mission", "op_1", mission.StatusActive)
			ms.PlanMode = tc.planMode
			ms.PlanModel, ms.PlanEffort, ms.Model = "opus", "high", "sonnet"
			ms.Usage = tc.usage

			out := renderCard(ms, testOperation("op_1", "T", 0), "", 50, false)
			if !strings.Contains(out, "$4.10") {
				t.Errorf("card lost its total:\n%s", out)
			}

			for _, want := range tc.wantLines {
				if !strings.Contains(out, want) {
					t.Errorf("card should show %q:\n%s", want, out)
				}
			}

			for _, absent := range tc.absent {
				if strings.Contains(out, absent) {
					t.Errorf("card should not contain %q:\n%s", absent, out)
				}
			}
		})
	}
}

func TestPhaseCostSurvivesALongModel(t *testing.T) {
	ms := testMission("ms_1", "mission", "op_1", mission.StatusActive)
	ms.PlanMode = true
	ms.PlanModel, ms.PlanEffort = "a-very-long-planning-model-name", "xhigh"
	ms.Usage = mission.Usage{
		PerModel: map[string]mission.ModelTokens{"m": {Output: 1}}, USD: 12.5,
		Phases: map[mission.Phase]mission.Usage{
			mission.PhasePlan: {PerModel: map[string]mission.ModelTokens{"m": {Output: 1}}, USD: 12.5},
		},
	}

	line := modelLine(ms, mission.PhasePlan, 24)
	if !strings.HasSuffix(line, " · $12.5") || lipgloss.Width(line) > 24 || !strings.Contains(line, "…") {
		t.Errorf("modelLine = %q", line)
	}
}

// Iterating names the model that did most of it, since that is where a model
// gets switched, and gives an unplanned mission a split worth showing.
func TestIterateModelLine(t *testing.T) {
	slice := func(model, effort string, phase mission.Phase, usd float64) mission.UsageSlice {
		return mission.UsageSlice{Model: model, Effort: effort, Phase: phase, Tokens: mission.ModelTokens{Output: 1}, USD: usd}
	}
	usage := func(slices ...mission.UsageSlice) mission.Usage {
		u := mission.Usage{Breakdown: slices, PerModel: map[string]mission.ModelTokens{}, Phases: map[mission.Phase]mission.Usage{}}
		for _, s := range slices {
			u.PerModel[s.Model] = u.PerModel[s.Model].Add(s.Tokens)
			u.USD += s.USD
			p := u.Phases[s.Phase]
			p.PerModel = map[string]mission.ModelTokens{s.Model: s.Tokens}
			p.USD += s.USD
			u.Phases[s.Phase] = p
		}
		return u
	}

	cases := []struct {
		name  string
		ms    mission.Mission
		phase mission.Phase
		want  string
	}{
		{name: "before any iteration", ms: mission.Mission{PlanMode: true, Usage: usage(slice("opus", "", mission.PhaseImplement, 1))}, phase: mission.PhaseIterate, want: "iterate: —"},
		{
			name:  "one model",
			ms:    mission.Mission{PlanMode: true, Usage: usage(slice("opus", "", mission.PhaseImplement, 1), slice("sonnet", "high", mission.PhaseIterate, 2))},
			phase: mission.PhaseIterate, want: "iterate: sonnet/high · $2.00",
		},
		{
			name:  "several models",
			ms:    mission.Mission{PlanMode: true, Usage: usage(slice("opus", "", mission.PhaseIterate, 1), slice("sonnet", "", mission.PhaseIterate, 3))},
			phase: mission.PhaseIterate, want: "iterate: sonnet +1 · $4.00",
		},
		{
			name:  "an unplanned mission splits once it iterates",
			ms:    mission.Mission{Model: "opus", Usage: usage(slice("opus", "", mission.PhaseImplement, 1), slice("opus", "", mission.PhaseIterate, 2))},
			phase: mission.PhaseImplement, want: "implement: opus · $1.00",
		},
		{
			name:  "an unplanned mission that has not iterated",
			ms:    mission.Mission{Model: "opus", Usage: usage(slice("opus", "", mission.PhaseImplement, 1))},
			phase: mission.PhaseImplement, want: "implement: opus",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := modelLine(tc.ms, tc.phase, 80); got != tc.want {
				t.Errorf("modelLine() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlanningToolUsesIndependentCatalog(t *testing.T) {
	form := newMissionForm(mission.Mission{ID: "draft", Tool: mission.ToolCodex, PlanMode: true, Model: "implementer"}, nil, "", Options{}, nil, time.Now())
	form.models = map[mission.Tool]mission.ModelSet{
		mission.ToolClaude: {Options: []mission.ModelOption{{Value: "planner"}}},
		mission.ToolCodex:  {Options: []mission.ModelOption{{Value: "implementer"}}},
	}
	form.cyclePlanTool("right")
	form.cyclePlanModel("right")
	if form.planningTool() != mission.ToolClaude || form.planModel != "planner" || form.model != "implementer" {
		t.Fatalf("form: planner %s/%s, implementer %s", form.planningTool(), form.planModel, form.model)
	}
	form.cyclePlanTool("right")
	if form.planTool != "" || form.planModel != "" || form.planEffort != "" {
		t.Fatal("old planning settings crossed tools")
	}
}
