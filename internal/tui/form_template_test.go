package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
)

func templateTestApp(t *testing.T) *App {
	t.Helper()

	a := testApp(t)
	a.snapshot = mission.Snapshot{Operations: []mission.Operation{{
		ID: "op1", Name: "ops", Repos: []mission.Repo{{Name: "proj", Path: "/src/proj"}},
	}}}
	a.opts.Templates = []PromptTemplate{
		{Name: "review", Prompt: "Review {ref}.", Repos: []string{"/src/lib", "/src/proj"}},
		{Name: "fix", Prompt: "Fix it.", Repos: []string{"/src/tools"}},
	}

	return a
}

// The new-mission form offers templates; choosing one fills the prompt and
// adds its repos, skipping those the operation already has, and switching
// takes back only what the previous template added.
func TestMissionFormAppliesTemplates(t *testing.T) {
	a := templateTestApp(t)
	a.Update(newMissionMsg{})

	form, ok := a.modal.(*missionForm)
	if !ok || !form.offersTemplate() {
		t.Fatalf("modal = %#v", a.modal)
	}

	form.moveField(1)
	if form.field != fieldMissionTemplate {
		t.Fatalf("tab from name landed on %d", form.field)
	}

	form.Update(tea.KeyMsg{Type: tea.KeySpace})

	if form.prompt.Value() != "Review {ref}." || form.repos.Value() != "/src/lib" {
		t.Fatalf("after review: prompt %q repos %q", form.prompt.Value(), form.repos.Value())
	}

	// A repo typed by hand survives switching templates.
	form.repos.SetValue(form.repos.Value() + "\n/src/mine")
	form.Update(tea.KeyMsg{Type: tea.KeySpace})

	if form.prompt.Value() != "Fix it." || form.repos.Value() != "/src/mine\n/src/tools" {
		t.Fatalf("after fix: prompt %q repos %q", form.prompt.Value(), form.repos.Value())
	}

	// An edited prompt is kept.
	form.prompt.SetValue("my own words")
	form.Update(tea.KeyMsg{Type: tea.KeySpace})

	if form.template.idx != noTemplate || form.prompt.Value() != "my own words" || form.repos.Value() != "/src/mine" {
		t.Fatalf("after none: idx %d prompt %q repos %q", form.template.idx, form.prompt.Value(), form.repos.Value())
	}

	if !strings.Contains(form.View(120, 60), "Template") {
		t.Fatal("template field not drawn")
	}
}

func TestMissionFormTemplatePicker(t *testing.T) {
	a := templateTestApp(t)
	a.Update(newMissionMsg{})

	form := a.modal.(*missionForm)
	form.focusField(fieldMissionTemplate)

	next, _ := form.Update(tea.KeyMsg{Type: tea.KeyEnter})

	list, ok := next.(*listModal)
	if !ok || len(list.items) != 3 {
		t.Fatalf("picker = %#v", next)
	}

	list.onPick("fix")

	if form.prompt.Value() != "Fix it." || form.repos.Value() != "/src/tools" {
		t.Fatalf("prompt %q repos %q", form.prompt.Value(), form.repos.Value())
	}
}

// Editing a mission, or having no templates, offers no template field.
func TestMissionFormHidesTemplateField(t *testing.T) {
	a := templateTestApp(t)
	a.Update(editMissionMsg{Mission: mission.Mission{ID: "m1", Name: "x", OperationID: "op1"}})

	if form := a.modal.(*missionForm); form.offersTemplate() {
		t.Fatal("edit form offers templates")
	}

	a.opts.Templates = nil
	a.Update(newMissionMsg{})

	if form := a.modal.(*missionForm); form.offersTemplate() || form.hidden(fieldMissionTemplate) == false {
		t.Fatal("form offers templates with none defined")
	}
}

// A template picked for an MR fills placeholders and adds its repos.
func TestMRMissionTemplateAddsRepos(t *testing.T) {
	a := templateTestApp(t)
	a.Update(mrTemplatePickedMsg{MR: testMR(9, gitlab.LaneRespond, "Add widgets"), OperationID: "op1", Template: "review"})

	form := a.modal.(*missionForm)
	if form.prompt.Value() != "Review g/proj!9." || form.repos.Value() != "/src/lib" {
		t.Fatalf("prompt %q repos %q", form.prompt.Value(), form.repos.Value())
	}
}

func TestMergeTemplateReposSkipsClashes(t *testing.T) {
	inherited := []mission.Repo{{Name: "proj", Path: "/src/proj"}}
	got, clashes := mergeTemplateRepos(inherited, nil, []mission.Repo{
		{Name: "proj", Path: "/other/proj"}, {Name: "lib", Path: "/src/lib"},
	})

	if len(got) != 1 || got[0].Path != "/src/lib" || len(clashes) != 1 || clashes[0] != "proj" {
		t.Fatalf("got %+v clashes %v", got, clashes)
	}
}

func TestTemplateFormSavesRepos(t *testing.T) {
	form := newTemplateForm(-1, PromptTemplate{}, nil, nil, git.ScanOptions{})
	form.name.SetValue("t")
	form.prompt.SetValue("p")
	form.repos.SetValue("/src/a\nnot-a-path")

	if next, _ := form.Update(tea.KeyMsg{Type: tea.KeyCtrlS}); next == nil || !strings.Contains(form.err, "not a full path") {
		t.Fatalf("uncompleted repo accepted: %q", form.err)
	}

	form.repos.SetValue("/src/a\n/src/b\n")

	next, cmd := form.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if next != nil {
		t.Fatalf("refused: %q", form.err)
	}

	msg := cmd().(submitTemplateMsg)
	if strings.Join(msg.Template.Repos, ",") != "/src/a,/src/b" {
		t.Fatalf("repos = %v", msg.Template.Repos)
	}
}
