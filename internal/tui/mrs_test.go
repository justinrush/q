package tui

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
)

// testMRTime is when every test MR last changed, so the newest-first sort
// leaves them in the order a test lists them.
var testMRTime = time.Now().Add(-time.Hour)

func testMR(iid int, lane gitlab.Lane, title string) gitlab.MR {
	return gitlab.MR{
		Instance: "work", Project: "g/proj", IID: iid, Title: title, Lane: lane,
		Author: "me", SourceBranch: "feat/" + title, TargetBranch: "main",
		WebURL: "https://gl/g/proj/-/merge_requests/1", SSHURL: "git@gl.example.com:g/proj.git",
		LocalPath: "/src/proj", UpdatedAt: testMRTime,
	}
}

func testGitLabState(mrs ...gitlab.MR) api.GitLabState {
	return api.GitLabState{
		Instances: []api.GitLabInstanceStatus{{
			Name: "work", URL: "https://gl", Refresh: 5 * time.Minute, User: "me",
			Stats: api.GitLabStats{Runs: 3, LastStart: time.Now().Add(-time.Minute), LastDuration: 1800 * time.Millisecond, P95: 2400 * time.Millisecond},
		}},
		MRs: mrs,
	}
}

func TestEveryMRBindingHasAHandler(t *testing.T) {
	view := NewMRBoard()

	for _, group := range view.keys.FullHelp() {
		for _, b := range group {
			for _, k := range b.Keys() {
				if _, ok := mrActions[k]; !ok {
					t.Errorf("key %q is bound to %q but has no handler", k, b.Help().Key)
				}
			}
		}
	}
}

func TestMRBoardRendersLanesAndStatus(t *testing.T) {
	view := NewMRBoard()
	view.SetSize(160, 40)
	view.SetState(testGitLabState(
		testMR(1, gitlab.LaneDraft, "drafty"),
		testMR(2, gitlab.LaneRespond, "needs answers"),
	))

	out := view.View()

	for _, want := range []string{"DEV: Draft 1", "DEV: Waiting 0", "DEV: Waiting on me 1", "PQA: Waiting on me 0", "PQA: Waiting on Dev 0", "drafty", "needs answers", "work every 5m", "p95 2.4s"} {
		if !strings.Contains(out, want) {
			t.Errorf("view missing %q:\n%s", want, out)
		}
	}
}

func TestMRBoardEmptyStates(t *testing.T) {
	view := NewMRBoard()
	view.SetSize(160, 40)

	if out := view.View(); !strings.Contains(out, "Loading") {
		t.Errorf("before any state: %s", out)
	}

	view.SetState(api.GitLabState{})

	if out := view.View(); !strings.Contains(out, "Press a to add one") {
		t.Errorf("with no instance: %s", out)
	}

	// Narrow terminals show one lane at a time and must not panic.
	view.SetSize(40, 10)
	view.SetState(testGitLabState(testMR(1, gitlab.LaneWaiting, "x")))
	_ = view.View()
}

func TestMRBoardSelectionFollowsTheCardAcrossRefreshes(t *testing.T) {
	view := NewMRBoard()
	view.SetSize(160, 40)
	view.SetState(testGitLabState(testMR(1, gitlab.LaneDraft, "a"), testMR(2, gitlab.LaneDraft, "b")))
	view.Update(keyMsg("j"))

	if mr, _ := view.Selected(); mr.IID != 2 {
		t.Fatalf("selected %d, want 2", mr.IID)
	}

	// A refresh that reorders the lane keeps the same card selected.
	view.SetState(testGitLabState(testMR(3, gitlab.LaneDraft, "c"), testMR(2, gitlab.LaneDraft, "b"), testMR(1, gitlab.LaneDraft, "a")))

	if mr, _ := view.Selected(); mr.IID != 2 {
		t.Fatalf("after refresh selected %d, want 2", mr.IID)
	}

	// When the card leaves, the cursor stays in range.
	view.SetState(testGitLabState(testMR(1, gitlab.LaneDraft, "a")))

	if mr, ok := view.Selected(); !ok || mr.IID != 1 {
		t.Fatalf("after removal selected %+v", mr)
	}
}

func TestMRKeysEmitIntents(t *testing.T) {
	view := NewMRBoard()
	view.SetState(testGitLabState(testMR(1, gitlab.LaneWaiting, "x")))
	view.Update(keyMsg("l")) // waiting lane

	cases := map[string]any{
		"o": openMRMsg{}, "n": mrMissionMsg{}, "c": closeMRMsg{}, "d": draftMRMsg{},
		"a": addGitLabMsg{}, "r": refreshGitLabMsg{}, "i": gitlabStatsMsg{},
	}

	for k, want := range cases {
		cmd := view.Update(keyMsg(k))
		if cmd == nil {
			t.Errorf("%s produced nothing", k)

			continue
		}

		if got := cmd(); typeName(got) != typeName(want) {
			t.Errorf("%s produced %T, want %T", k, got, want)
		}
	}

	// Card actions on an empty lane do nothing.
	view.Update(keyMsg("h"))

	for _, k := range []string{"o", "n", "c", "d"} {
		if cmd := view.Update(keyMsg(k)); cmd != nil {
			t.Errorf("%s on an empty lane produced a command", k)
		}
	}
}

func typeName(v any) string { return fmt.Sprintf("%T", v) }

func TestCloseAndDraftAskFirst(t *testing.T) {
	a := testApp(t)
	mr := testMR(4, gitlab.LaneWaiting, "Fix the thing")

	a.Update(closeMRMsg{MR: mr})

	confirm, ok := a.modal.(*confirmModal)
	if !ok || !strings.Contains(confirm.body, `Are you sure you want to close "Fix the thing"?`) {
		t.Fatalf("close modal = %#v", a.modal)
	}

	a.modal = nil
	a.Update(draftMRMsg{MR: mr})

	confirm, ok = a.modal.(*confirmModal)
	if !ok || !strings.Contains(confirm.body, `set "Fix the thing" to draft`) {
		t.Fatalf("draft modal = %#v", a.modal)
	}

	a.modal = nil
	mr.Draft = true

	if _, cmd := a.Update(draftMRMsg{MR: mr}); a.modal != nil || cmd == nil {
		t.Fatal("an MR that is already a draft should only toast")
	}
}

func TestMissionForMR(t *testing.T) {
	mr := testMR(7, gitlab.LaneRespond, "Add widgets")

	t.Run("adds the repo when the operation lacks it", func(t *testing.T) {
		op := mission.Operation{ID: "op1", Repos: []mission.Repo{{Name: "other", Path: "/src/other"}}}

		ms, note, err := missionForMR(mr, op, "do it")
		if err != nil || note != "" {
			t.Fatal(err, note)
		}

		if len(ms.ExtraRepos) != 1 || ms.ExtraRepos[0].Path != "/src/proj" || ms.ExtraRepos[0].Name != "proj" {
			t.Fatalf("extra repos = %+v", ms.ExtraRepos)
		}

		if ms.CheckoutBranches["proj"] != "feat/Add widgets" || ms.OperationID != "op1" {
			t.Fatalf("mission = %+v", ms)
		}

		if ms.Name != "!7 proj" || ms.Prompt != "do it" {
			t.Fatalf("name %q prompt %q", ms.Name, ms.Prompt)
		}
	})

	t.Run("reuses the operation's repo matched by origin", func(t *testing.T) {
		op := mission.Operation{ID: "op1", Repos: []mission.Repo{{Name: "proj-main", Path: "/elsewhere/proj", URL: "gl.example.com/g/proj"}}}

		ms, _, err := missionForMR(mr, op, "do it")
		if err != nil {
			t.Fatal(err)
		}

		if len(ms.ExtraRepos) != 0 || ms.CheckoutBranches["proj-main"] == "" {
			t.Fatalf("mission = %+v", ms)
		}
	})

	t.Run("refuses a name clash", func(t *testing.T) {
		op := mission.Operation{ID: "op1", Name: "ops", Repos: []mission.Repo{{Name: "proj", Path: "/other/proj"}}}

		if _, _, err := missionForMR(mr, op, "do it"); err == nil {
			t.Fatal("expected an error")
		}
	})

	t.Run("a fork branches from the target", func(t *testing.T) {
		fork := mr
		fork.SourceProject = "someone/proj"

		ms, note, err := missionForMR(fork, mission.Operation{ID: "op1"}, "")
		if err != nil || note == "" || ms.BaseBranches["proj"] != "main" || len(ms.CheckoutBranches) != 0 {
			t.Fatalf("mission = %+v note %q err %v", ms, note, err)
		}
	})

	t.Run("needs a local checkout", func(t *testing.T) {
		missing := mr
		missing.LocalPath = ""

		if _, _, err := missionForMR(missing, mission.Operation{ID: "op1"}, ""); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestGitLabFormValidates(t *testing.T) {
	form := newGitLabForm()

	if next, _ := form.Update(tea.KeyMsg{Type: tea.KeyCtrlS}); next == nil || form.err == "" {
		t.Fatal("an empty form was accepted")
	}

	form.fields[0].SetValue("work")
	form.fields[1].SetValue("https://gl.example.com")
	form.fields[2].SetValue("10m")

	next, cmd := form.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if next != nil || cmd == nil {
		t.Fatalf("valid form not submitted: %s", form.err)
	}

	msg, ok := cmd().(submitGitLabMsg)
	if !ok || msg.Instance.Name != "work" || msg.Instance.Refresh != 10*time.Minute {
		t.Fatalf("submitted %#v", msg)
	}
}

func TestMRTabIsReachable(t *testing.T) {
	a := testApp(t)
	a.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	a.Update(keyMsg("M"))

	if a.active != tabMRs {
		t.Fatalf("active = %d", a.active)
	}

	if out := a.View(); !strings.Contains(out, "MRs") {
		t.Fatalf("header lacks the tab:\n%s", out)
	}

	// The third tab is clickable in the header.
	a.active = tabBoard
	x := 2 + len(" Board ") + 1 + len(" Operations ") + 1 + 1
	a.Update(tea.MouseMsg{X: x, Y: 0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})

	if a.active != tabMRs {
		t.Fatalf("click at %d selected tab %d", x, a.active)
	}
}

func TestMRBoardSortsLanesNewestFirst(t *testing.T) {
	view := NewMRBoard()
	view.SetSize(160, 40)

	old := testMR(1, gitlab.LaneWaiting, "old")
	old.UpdatedAt = time.Now().Add(-48 * time.Hour)
	fresh := testMR(2, gitlab.LaneWaiting, "fresh")
	fresh.UpdatedAt = time.Now().Add(-time.Minute)
	mid := testMR(3, gitlab.LaneWaiting, "mid")
	mid.UpdatedAt = time.Now().Add(-3 * time.Hour)

	view.SetState(testGitLabState(old, fresh, mid))

	var got []string
	for _, mr := range view.lanes[1] {
		got = append(got, mr.Title)
	}

	if strings.Join(got, ",") != "fresh,mid,old" {
		t.Fatalf("lane order = %v", got)
	}
}

func TestMRBoardFiltersByProject(t *testing.T) {
	view := NewMRBoard()
	view.SetSize(160, 40)

	a := testMR(1, gitlab.LaneWaiting, "in a")
	b := testMR(2, gitlab.LaneWaiting, "in b")
	b.Project = "g/other"

	view.SetState(testGitLabState(a, b))

	names, counts := view.Projects()
	if strings.Join(names, ",") != "g/other,g/proj" || counts["g/proj"] != 1 {
		t.Fatalf("Projects = %v %v", names, counts)
	}

	if cmd := view.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")}); cmd == nil {
		t.Fatal("/ emitted nothing")
	} else if _, ok := cmd().(mrFilterPromptMsg); !ok {
		t.Fatalf("/ emitted %T", cmd())
	}

	view.SetFilter("g/other")

	if out := view.View(); strings.Contains(out, "in a") || !strings.Contains(out, "in b") {
		t.Fatalf("filtered view:\n%s", out)
	}

	if view.FilterLabel() != "filter: g/other" {
		t.Fatalf("FilterLabel = %q", view.FilterLabel())
	}

	view.Update(tea.KeyMsg{Type: tea.KeyEsc})

	if out := view.View(); !strings.Contains(out, "in a") || view.FilterLabel() != "" {
		t.Fatalf("esc did not clear the filter:\n%s", out)
	}
}

func TestMRProjectPickerFiltersWhileTyping(t *testing.T) {
	a := testApp(t)
	a.active = tabMRs
	a.width, a.height = 100, 24
	first := testMR(1, gitlab.LaneWaiting, "first")
	first.Project = "g/jq"
	second := testMR(2, gitlab.LaneWaiting, "second")
	second.Project = "g/jq-kit"
	other := testMR(3, gitlab.LaneWaiting, "other")
	a.mrs.SetState(testGitLabState(first, second, other))

	press := func(key tea.KeyMsg) {
		_, cmd := a.Update(key)
		if cmd != nil {
			a.Update(cmd())
		}
	}
	typeText := func(value string) {
		for _, r := range value {
			press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
	enter := tea.KeyMsg{Type: tea.KeyEnter}

	typeText("/")
	typeText("JQ")
	out := a.View()
	if !strings.Contains(out, second.Project) || strings.Contains(out, other.Project) {
		t.Fatalf("picker did not filter projects:\n%s", out)
	}

	typeText("x")
	press(enter)
	if a.modal == nil || !strings.Contains(a.View(), "no matches") {
		t.Fatal("enter on an empty result dismissed the picker")
	}

	press(tea.KeyMsg{Type: tea.KeyBackspace})
	press(tea.KeyMsg{Type: tea.KeyDown})
	press(enter)
	if a.modal != nil || a.mrs.FilterLabel() != "filter: "+second.Project {
		t.Fatalf("selected filter = %q", a.mrs.FilterLabel())
	}

	typeText("/")
	press(enter)
	if a.modal != nil || a.mrs.FilterLabel() != "" {
		t.Fatal("selecting all repos did not clear the filter")
	}
}

func TestMRBoardColorsReposApart(t *testing.T) {
	view := NewMRBoard()

	mrs := make([]gitlab.MR, 0, 6)
	for i := range 6 {
		mr := testMR(i+1, gitlab.LaneWaiting, fmt.Sprint(i))
		mr.Project = fmt.Sprintf("g/repo%d", i)
		mrs = append(mrs, mr)
	}

	view.SetState(testGitLabState(mrs...))

	seen := map[int]string{}
	for _, mr := range mrs {
		c := view.ProjectColor(mr.Project)
		if other, ok := seen[c]; ok {
			t.Fatalf("%s and %s share color %d", mr.Project, other, c)
		}

		seen[c] = mr.Project
	}

	before := view.ProjectColor("g/repo3")
	view.SetState(testGitLabState(mrs[3:]...))

	if view.ProjectColor("g/repo3") != before {
		t.Fatal("a repo changed color between refreshes")
	}
}

func TestMRBoardDoubleClickOpens(t *testing.T) {
	view := NewMRBoard()
	view.SetSize(160, 40)
	view.SetState(testGitLabState(testMR(1, gitlab.LaneDraft, "drafty")))

	click := tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}

	if cmd := view.HandleMouse(click, 2, 3); cmd != nil {
		t.Fatal("a single click should only select")
	}

	cmd := view.HandleMouse(click, 2, 3)
	if cmd == nil {
		t.Fatal("double click emitted nothing")
	}

	if msg, ok := cmd().(openMRMsg); !ok || msg.MR.IID != 1 {
		t.Fatalf("double click emitted %#v", cmd())
	}
}

func TestExpandTemplate(t *testing.T) {
	mr := testMR(42, gitlab.LaneRespond, "Add widgets")

	got := expandTemplate("Review {ref} ({repo}, {project}) !{iid}: {title}\n{url}\n{source} -> {target} by {author}\n{\"json\": {unknown}}", mr)
	want := "Review g/proj!42 (proj, g/proj) !42: Add widgets\n" + mr.WebURL +
		"\nfeat/Add widgets -> main by me\n{\"json\": {unknown}}"

	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// After the operation, n on an MR asks for a template, always offering blank
// first, and the form opens with the expanded template as its prompt.
func TestMRMissionPicksATemplate(t *testing.T) {
	a := testApp(t)
	op := mission.Operation{ID: "op1", Name: "ops", Repos: []mission.Repo{{Name: "proj", Path: "/src/proj"}}}
	a.snapshot = mission.Snapshot{Operations: []mission.Operation{op}}
	a.opts.Templates = []PromptTemplate{{Name: "review", Prompt: "Review {ref}.\nBe thorough."}}
	mr := testMR(9, gitlab.LaneRespond, "Add widgets")

	a.Update(mrOperationPickedMsg{MR: mr, OperationID: "op1"})

	list, ok := a.modal.(*listModal)
	if !ok || len(list.items) != 2 || list.items[0].Label != "blank" || list.items[1].Label != "review" {
		t.Fatalf("template picker = %#v", a.modal)
	}

	for _, tc := range []struct{ key, prompt string }{
		{blankTemplateKey, ""},
		{"review", "Review g/proj!9.\nBe thorough."},
	} {
		a.modal = nil
		a.Update(mrTemplatePickedMsg{MR: mr, OperationID: "op1", Template: tc.key})

		form, ok := a.modal.(*missionForm)
		if !ok {
			t.Fatalf("modal = %#v", a.modal)
		}

		if form.name.Value() != "!9 proj" || form.prompt.Value() != tc.prompt {
			t.Fatalf("%q: name %q prompt %q", tc.key, form.name.Value(), form.prompt.Value())
		}
	}
}

func TestTemplateFormValidates(t *testing.T) {
	all := []PromptTemplate{{Name: "review", Prompt: "x"}, {Name: "fix", Prompt: "y"}}
	form := newTemplateForm(-1, PromptTemplate{}, all, nil, git.ScanOptions{})

	submit := func() (modal, tea.Cmd) { return form.Update(tea.KeyMsg{Type: tea.KeyCtrlS}) }

	if next, _ := submit(); next == nil || form.err == "" {
		t.Fatal("an empty template was accepted")
	}

	form.name.SetValue("Blank")
	form.prompt.SetValue("p")

	if next, _ := submit(); next == nil || !strings.Contains(form.err, "always offered") {
		t.Fatalf("blank accepted: %q", form.err)
	}

	form.name.SetValue("Review")

	if next, _ := submit(); next == nil || !strings.Contains(form.err, "already exists") {
		t.Fatalf("duplicate accepted: %q", form.err)
	}

	// Editing a template may keep its own name.
	form = newTemplateForm(0, all[0], all, nil, git.ScanOptions{})

	next, cmd := submit()
	if next != nil || cmd == nil {
		t.Fatalf("edit refused: %q", form.err)
	}

	if msg, ok := cmd().(submitTemplateMsg); !ok || msg.Index != 0 || msg.Template.Name != "review" {
		t.Fatalf("submitted %#v", msg)
	}
}

func TestTemplatesAreSavedAndShown(t *testing.T) {
	a := testApp(t)

	var saved []PromptTemplate

	a.opts.SaveTemplates = func(_ context.Context, templates []PromptTemplate) error {
		saved = templates

		return nil
	}

	run := func(msg tea.Msg) {
		t.Helper()

		for msg != nil {
			_, cmd := a.Update(msg)
			if cmd == nil {
				return
			}

			msg = cmd()
		}
	}

	run(submitTemplateMsg{Index: -1, Template: PromptTemplate{Name: "review", Prompt: "r"}})
	run(submitTemplateMsg{Index: -1, Template: PromptTemplate{Name: "fix", Prompt: "f"}})
	run(submitTemplateMsg{Index: 0, Template: PromptTemplate{Name: "review", Prompt: "r2"}})

	if len(saved) != 2 || saved[0].Prompt != "r2" || saved[1].Name != "fix" || len(a.opts.Templates) != 2 {
		t.Fatalf("saved %+v opts %+v", saved, a.opts.Templates)
	}

	a.Update(deleteTemplateMsg{Index: 0})

	confirm, ok := a.modal.(*confirmModal)
	if !ok {
		t.Fatalf("modal = %#v", a.modal)
	}

	run(confirm.onConfirm())

	if len(saved) != 1 || saved[0].Name != "fix" {
		t.Fatalf("after delete saved %+v", saved)
	}

	a.active = tabTemplates
	a.width, a.height = 120, 30
	a.modal = nil
	a.templates.SetSize(120, 27)

	if out := a.View(); !strings.Contains(out, "fix") || !strings.Contains(out, "{ref}") {
		t.Fatalf("templates view:\n%s", out)
	}
}

// A template that names an agent opens the form on it, and a template that
// names only an effort keeps it over the agent's default.
func TestMRMissionTemplateSetsTheAgent(t *testing.T) {
	a := testApp(t)
	op := mission.Operation{ID: "op1", Name: "ops", Repos: []mission.Repo{{Name: "proj", Path: "/src/proj"}}}
	a.snapshot = mission.Snapshot{Operations: []mission.Operation{op}}
	a.opts.Templates = []PromptTemplate{
		{Name: "pqa", Prompt: "Fix {ref}", Tool: mission.ToolCodex, Model: "gpt-x", Effort: "high"},
	}

	a.Update(mrTemplatePickedMsg{MR: testMR(9, gitlab.LaneRespond, "w"), OperationID: "op1", Template: "pqa"})

	form, ok := a.modal.(*missionForm)
	if !ok {
		t.Fatalf("modal = %#v", a.modal)
	}

	if form.tool != mission.ToolCodex || form.model != "gpt-x" || form.effort != "high" {
		t.Fatalf("form agent = %s %q %q", form.tool, form.model, form.effort)
	}
}

func TestTemplateFormEditsTheAgent(t *testing.T) {
	models := map[mission.Tool]mission.ModelSet{
		mission.ToolClaude: {
			Default: "sonnet",
			Options: []mission.ModelOption{
				{Value: "sonnet", Efforts: []string{"low", "high"}},
				{Value: "opus", Efforts: []string{"low", "high", "max"}},
				{Value: "haiku"},
			},
		},
	}

	form := newTemplateForm(-1, PromptTemplate{}, nil, models, git.ScanOptions{})
	form.name.SetValue("pqa")
	form.prompt.SetValue("p")

	press := func(k tea.KeyMsg) modal {
		next, _ := form.Update(k)

		return next
	}
	space := tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	tab := tea.KeyMsg{Type: tea.KeyTab}

	// With no agent, the model and effort cannot be chosen.
	form.focusField(fieldTemplateModel)
	press(space)

	if form.model != "" {
		t.Fatalf("a model was chosen without an agent: %q", form.model)
	}

	// The agent cycles from none through every known agent.
	form.focusField(fieldTemplateTool)
	press(space)

	if form.tool != mission.Tools[0] {
		t.Fatalf("tool = %q, want %q", form.tool, mission.Tools[0])
	}

	for form.tool != mission.ToolClaude {
		press(space)
	}

	// The model cycles through the catalog, after the agent's own default.
	press(tab)
	press(space)
	press(space)

	if form.model != "opus" {
		t.Fatalf("model = %q, want opus", form.model)
	}

	// The effort cycles through what that model takes.
	press(tab)
	press(space)
	press(space)
	press(space)

	if form.effort != "max" {
		t.Fatalf("effort = %q, want max", form.effort)
	}

	// Moving to a model that does not take that effort drops it.
	form.focusField(fieldTemplateModel)
	press(tea.KeyMsg{Type: tea.KeyLeft})

	if form.model != "sonnet" || form.effort != "" {
		t.Fatalf("model %q effort %q, want sonnet and none", form.model, form.effort)
	}

	// Enter on the model opens the picker, which takes a typed model as is.
	picker, ok := press(tea.KeyMsg{Type: tea.KeyEnter}).(*modelPicker)
	if !ok {
		t.Fatal("enter did not open the model picker")
	}

	picker.query.SetValue("claude-custom-1")

	if next, _ := picker.Update(tea.KeyMsg{Type: tea.KeyEnter}); next != form {
		t.Fatalf("picker returned to %T, want the template form", next)
	}

	form.effort = "high"

	next, cmd := form.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if next != nil || cmd == nil {
		t.Fatalf("refused: %q", form.err)
	}

	want := PromptTemplate{Name: "pqa", Prompt: "p", Tool: mission.ToolClaude, Model: "claude-custom-1", Effort: "high"}
	if msg, ok := cmd().(submitTemplateMsg); !ok || !reflect.DeepEqual(msg.Template, want) {
		t.Fatalf("submitted %#v", cmd())
	}

	// Switching agent drops the model and effort, which mean nothing to another.
	form.focusField(fieldTemplateTool)
	press(space)

	if form.model != "" || form.effort != "" {
		t.Fatalf("model %q effort %q survived an agent switch", form.model, form.effort)
	}

	// A saved template naming an agent q no longer knows is still refused.
	form = newTemplateForm(-1, PromptTemplate{Name: "x", Prompt: "p", Tool: "gpt"}, nil, nil, git.ScanOptions{})
	if next, _ := form.Update(tea.KeyMsg{Type: tea.KeyCtrlS}); next == nil || !strings.Contains(form.err, "not one of") {
		t.Fatalf("an unknown agent was accepted: %q", form.err)
	}

	// Enter moves through the one-line fields and adds a newline in the prompt.
	form = newTemplateForm(-1, PromptTemplate{}, nil, nil, git.ScanOptions{})
	for range fieldTemplatePrompt {
		form.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}

	if form.focus != fieldTemplatePrompt {
		t.Fatalf("focus = %d", form.focus)
	}
}

func TestMRBoardZTogglesTheFocusedLane(t *testing.T) {
	view := NewMRBoard()
	view.SetSize(160, 40)
	view.SetState(testGitLabState(
		testMR(1, gitlab.LaneDraft, "drafty"),
		testMR(2, gitlab.LaneRespond, "needs answers"),
	))

	before := view.laneWidths()
	view.Update(keyMsg("z"))

	widths := view.laneWidths()
	if widths[0] != collapsedMRLaneWidth {
		t.Fatalf("collapsed lane width = %d, want %d", widths[0], collapsedMRLaneWidth)
	}

	if widths[1] <= before[1] {
		t.Errorf("open lanes did not widen: %d -> %d", before[1], widths[1])
	}

	total := len(widths) - 1
	for _, w := range widths {
		total += w
	}

	if total != 160 {
		t.Errorf("lanes fill %d columns, want 160", total)
	}

	out := view.View()
	if strings.Contains(out, "drafty") || !strings.Contains(out, "▸1") {
		t.Errorf("collapsed lane still shows its cards:\n%s", out)
	}

	// No card action reaches a card that is folded away.
	if cmd := view.Update(keyMsg("o")); cmd != nil {
		t.Error("o on a collapsed lane produced a command")
	}

	view.Update(keyMsg("z"))

	if !strings.Contains(view.View(), "drafty") {
		t.Error("z did not expand the lane again")
	}

	if !reflect.DeepEqual(view.laneWidths(), before) {
		t.Errorf("widths after expanding = %v, want %v", view.laneWidths(), before)
	}
}
