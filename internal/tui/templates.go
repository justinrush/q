package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/paths"
	"github.com/justinrush/q/internal/tui/keys"
	"github.com/justinrush/q/internal/tui/styles"
	"github.com/justinrush/q/internal/watch"
)

// PromptTemplate is a named starting point for a mission: a prompt, and the
// repositories the mission adds to its operation's.
//
// Its prompt may carry placeholders, which templatePlaceholders lists, filled
// in from the MR when the mission is started on one.
type PromptTemplate struct {
	Name   string
	Prompt string
	// Repos are checkout paths, one per repository.
	Repos []string
	// Tool, Model and Effort are the agent a mission from the template runs
	// on. Empty Tool leaves the form's agent alone.
	Tool   mission.Tool
	Model  string
	Effort string
}

// repos returns the template's repositories as mission repos.
func (p PromptTemplate) repos() []mission.Repo {
	return parseRepoLines(strings.Join(p.Repos, "\n"))
}

// mergeTemplateRepos adds a template's repos to extra, skipping any the
// operation or extra already holds by path, and any whose name is taken by a
// different checkout, which the daemon would refuse. It reports the names it
// skipped for a clash.
func mergeTemplateRepos(inherited, extra, template []mission.Repo) ([]mission.Repo, []string) {
	out := slices.Clone(extra)

	var clashes []string

	for _, repo := range template {
		dup, clash := false, false

		for _, have := range append(slices.Clone(inherited), out...) {
			switch {
			case filepath.Clean(have.Path) == filepath.Clean(repo.Path):
				dup = true
			case have.Name == repo.Name:
				clash = true
			}
		}

		switch {
		case dup:
		case clash:
			clashes = append(clashes, repo.Name)
		default:
			out = append(out, repo)
		}
	}

	return out, clashes
}

// blankTemplateKey is the picker key of the always-present "blank" choice. It
// cannot collide with a template, because a template needs a name.
const blankTemplateKey = ""

// templatePlaceholders lists what a template's prompt may reference.
var templatePlaceholders = watch.Placeholders

// expandTemplate fills a template's placeholders from an MR.
func expandTemplate(prompt string, mr gitlab.MR) string { return watch.Expand(prompt, mr) }

// The messages the template view and its form emit.
type (
	// newTemplateMsg asks for the new-template form.
	newTemplateMsg struct{}
	// editTemplateMsg asks for a template's editor.
	editTemplateMsg struct{ Index int }
	// deleteTemplateMsg asks to confirm deleting a template.
	deleteTemplateMsg struct{ Index int }
	// submitTemplateMsg carries a completed template form. Index is -1 for a
	// new template.
	submitTemplateMsg struct {
		Index    int
		Template PromptTemplate
	}
	// saveTemplatesMsg asks to persist a new template list.
	saveTemplatesMsg struct {
		Templates []PromptTemplate
		Done      string
	}
	// templatesSavedMsg reports the outcome of persisting templates.
	templatesSavedMsg struct {
		Templates []PromptTemplate
		Done      string
		Err       error
	}
)

// Templates is the prompt template view: a list on the left, the selected
// template's prompt on the right.
type Templates struct {
	keys keys.Templates

	templates []PromptTemplate
	width     int
	height    int
	cursor    int

	lastClickTime   time.Time
	lastClickCursor int
}

// NewTemplates returns a template view holding templates.
func NewTemplates(templates []PromptTemplate) *Templates {
	return &Templates{keys: keys.NewTemplates(), templates: templates, lastClickCursor: -1}
}

// SetTemplates replaces the view's data.
func (t *Templates) SetTemplates(templates []PromptTemplate) {
	t.templates = templates
	t.cursor = clamp(t.cursor, max(0, len(templates)-1))
}

// SetSize records the terminal size.
func (t *Templates) SetSize(width, height int) { t.width, t.height = width, height }

// Help returns the view's bindings.
func (t *Templates) Help() []key.Binding { return t.keys.ShortHelp() }

// FullHelp returns the view's grouped bindings.
func (t *Templates) FullHelp() [][]key.Binding { return t.keys.FullHelp() }

// Title names the view.
func (t *Templates) Title() string { return "Templates" }

// Update handles a keypress.
func (t *Templates) Update(msg tea.KeyMsg) tea.Cmd {
	switch {
	case key.Matches(msg, t.keys.Up):
		t.cursor = clamp(t.cursor-1, max(0, len(t.templates)-1))
	case key.Matches(msg, t.keys.Down):
		t.cursor = clamp(t.cursor+1, max(0, len(t.templates)-1))
	case key.Matches(msg, t.keys.New):
		return emit(newTemplateMsg{})
	case key.Matches(msg, t.keys.Edit):
		if len(t.templates) > 0 {
			return emit(editTemplateMsg{Index: t.cursor})
		}
	case key.Matches(msg, t.keys.Delete):
		if len(t.templates) > 0 {
			return emit(deleteTemplateMsg{Index: t.cursor})
		}
	}

	return nil
}

// HandleMouse selects a template on click, edits it on double-click, and
// scrolls the list with the wheel.
func (t *Templates) HandleMouse(msg tea.MouseMsg, x, y int) tea.Cmd {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		t.cursor = clamp(t.cursor-1, max(0, len(t.templates)-1))

		return nil
	case tea.MouseButtonWheelDown:
		t.cursor = clamp(t.cursor+1, max(0, len(t.templates)-1))

		return nil
	}

	if msg.Action != tea.MouseActionPress || msg.Button != tea.MouseButtonLeft || x >= t.listWidth() {
		return nil
	}

	// Row 0 is the header.
	row := y - 1
	if row < 0 || row >= len(t.templates) {
		return nil
	}

	t.cursor = row

	now := time.Now()
	if t.lastClickCursor == row && now.Sub(t.lastClickTime) < 400*time.Millisecond {
		t.lastClickTime, t.lastClickCursor = time.Time{}, -1

		return emit(editTemplateMsg{Index: row})
	}

	t.lastClickTime, t.lastClickCursor = now, row

	return nil
}

func (t *Templates) listWidth() int { return max(t.width*listPaneRatio/100, 24) }

// View renders the template view.
func (t *Templates) View() string {
	if len(t.templates) == 0 {
		return styles.CardDetail.Render("No prompt templates yet. Press a to add one.\n\n" +
			"The new-mission form offers these as a starting prompt and repos, and\n" +
			"pressing n on the MRs tab offers them, plus blank, for a mission on an MR.\n\n" +
			placeholderHelp())
	}

	listWidth := t.listWidth()
	detailWidth := t.width - listWidth - 2

	if detailWidth < 20 {
		return t.renderList(t.width)
	}

	return lipgloss.JoinHorizontal(lipgloss.Top, t.renderList(listWidth), "  ", t.renderDetail(detailWidth))
}

func (t *Templates) renderList(width int) string {
	rows := []string{styles.LaneHeaderFocused.Render("TEMPLATES")}

	for i, tmpl := range t.templates {
		name := styles.Truncate(tmpl.Name, max(1, width-2))
		if i == t.cursor {
			rows = append(rows, "▸ "+lipgloss.NewStyle().Foreground(styles.Accent).Bold(true).Render(name))
		} else {
			rows = append(rows, "  "+name)
		}
	}

	return strings.Join(rows, "\n")
}

func (t *Templates) renderDetail(width int) string {
	tmpl := t.templates[clamp(t.cursor, len(t.templates)-1)]

	rows := []string{
		lipgloss.NewStyle().Foreground(styles.Accent).Bold(true).Render(tmpl.Name),
		styles.CardDetail.Render(templateAgent(tmpl)),
		"",
		lipgloss.NewStyle().Width(width).Render(tmpl.Prompt),
		"",
	}

	if len(tmpl.Repos) > 0 {
		rows = append(rows, styles.FieldLabel.Render("Repos"))
		for _, repo := range tmpl.Repos {
			rows = append(rows, "  "+styles.Truncate(paths.Display(repo), max(1, width-2)))
		}

		rows = append(rows, "")
	}

	rows = append(rows, styles.CardDetail.Render(placeholderHelp()))

	return strings.Join(rows, "\n")
}

// placeholderHelp documents the placeholders a template may use.
func placeholderHelp() string {
	lines := []string{"Placeholders filled in from the MR:"}
	for _, p := range templatePlaceholders {
		lines = append(lines, fmt.Sprintf("  %-10s %s", p.Name, p.Desc))
	}

	return strings.Join(lines, "\n")
}

// templateForm edits one template.
type templateForm struct {
	index  int
	name   *textArea
	tool   *textArea
	model  *textArea
	effort *textArea
	prompt *textArea
	repos  *repoField
	focus  int
	err    string
	// taken holds the other templates' names, so a duplicate is refused while
	// the prompt is still on screen.
	taken []string
}

// templateForm fields, in tab order.
const (
	fieldTemplateName = iota
	fieldTemplateTool
	fieldTemplateModel
	fieldTemplateEffort
	fieldTemplatePrompt
	fieldTemplateRepos
	fieldTemplateCount
)

func newTemplateForm(index int, tmpl PromptTemplate, all []PromptTemplate, scan git.ScanOptions) *templateForm {
	f := &templateForm{
		index:  index,
		name:   newTextArea(tmpl.Name, false),
		tool:   newTextArea(string(tmpl.Tool), false),
		model:  newTextArea(tmpl.Model, false),
		effort: newTextArea(tmpl.Effort, false),
		prompt: newTextArea(tmpl.Prompt, true),
		repos:  newRepoField(tmpl.repos(), scan),
	}

	f.prompt.area.SetHeight(12)
	f.tool.Blur()
	f.model.Blur()
	f.effort.Blur()
	f.prompt.Blur()
	f.repos.Blur()

	for i, other := range all {
		if i != index {
			f.taken = append(f.taken, other.Name)
		}
	}

	return f
}

// Update implements modal. Enter in the prompt adds a newline and in the repos
// completes a path, so tab moves between fields and ctrl+s saves.
func (f *templateForm) Update(msg tea.KeyMsg) (modal, tea.Cmd) {
	switch msg.String() {
	case keyEsc:
		return nil, emit(modalDismissed{})
	case keyTab:
		f.focusField((f.focus + 1) % fieldTemplateCount)

		return f, nil
	case keyShiftTab:
		f.focusField((f.focus + fieldTemplateCount - 1) % fieldTemplateCount)

		return f, nil
	case keySave:
		return f.submit()
	case keyEnter:
		switch f.focus {
		case fieldTemplateName, fieldTemplateTool, fieldTemplateModel, fieldTemplateEffort:
			f.focusField(f.focus + 1)

			return f, nil
		case fieldTemplateRepos:
			next, err := f.repos.complete(f, msg)
			f.err = err

			return next, nil
		}
	}

	switch f.focus {
	case fieldTemplateName:
		f.name.Update(msg)
	case fieldTemplateTool:
		f.tool.Update(msg)
	case fieldTemplateModel:
		f.model.Update(msg)
	case fieldTemplateEffort:
		f.effort.Update(msg)
	case fieldTemplatePrompt:
		f.prompt.Update(msg)
	case fieldTemplateRepos:
		f.repos.Update(msg)
	}

	return f, nil
}

func (f *templateForm) focusField(field int) {
	f.focus = field

	f.name.Blur()
	f.tool.Blur()
	f.model.Blur()
	f.effort.Blur()
	f.prompt.Blur()
	f.repos.Blur()

	switch field {
	case fieldTemplateName:
		_ = f.name.Focus()
	case fieldTemplateTool:
		_ = f.tool.Focus()
	case fieldTemplateModel:
		_ = f.model.Focus()
	case fieldTemplateEffort:
		_ = f.effort.Focus()
	case fieldTemplatePrompt:
		_ = f.prompt.Focus()
	case fieldTemplateRepos:
		_ = f.repos.Focus()
	}
}

func (f *templateForm) submit() (modal, tea.Cmd) {
	tmpl := PromptTemplate{
		Name:   strings.TrimSpace(f.name.Value()),
		Prompt: strings.TrimRight(f.prompt.Value(), " \n\t"),
		Tool:   mission.Tool(strings.TrimSpace(f.tool.Value())),
		Model:  strings.TrimSpace(f.model.Value()),
		Effort: strings.TrimSpace(f.effort.Value()),
	}

	if err := validateTemplate(tmpl); err != nil {
		f.err = err.Error()

		return f, nil
	}

	if line := firstUncompletedRepo(f.repos.Value()); line != "" {
		f.err = strconv.Quote(line) + " is not a full path: press enter on that line to complete it"
		f.focusField(fieldTemplateRepos)

		return f, nil
	}

	for _, repo := range parseRepoLines(f.repos.Value()) {
		tmpl.Repos = append(tmpl.Repos, repo.Path)
	}

	for _, name := range f.taken {
		if strings.EqualFold(name, tmpl.Name) {
			f.err = "a template named " + name + " already exists"

			return f, nil
		}
	}

	return nil, emit(submitTemplateMsg{Index: f.index, Template: tmpl})
}

func validateTemplate(tmpl PromptTemplate) error {
	if tmpl.Name == "" {
		return errors.New("a template needs a name")
	}

	if strings.EqualFold(tmpl.Name, "blank") {
		return errors.New(`"blank" is always offered; pick another name`)
	}

	if strings.TrimSpace(tmpl.Prompt) == "" {
		return errors.New("a template needs a prompt")
	}

	if tmpl.Tool != "" && !tmpl.Tool.Valid() {
		return fmt.Errorf("agent %q is not one of %s", tmpl.Tool, toolNames())
	}

	if tmpl.Tool == "" && (tmpl.Model != "" || tmpl.Effort != "") {
		return errors.New("a model or effort needs an agent to belong to")
	}

	return nil
}

// toolNames lists the agents a template may name.
func toolNames() string {
	names := make([]string, 0, len(mission.Tools))
	for _, t := range mission.Tools {
		names = append(names, string(t))
	}

	return strings.Join(names, ", ")
}

// templateAgent says what a template runs on.
func templateAgent(tmpl PromptTemplate) string {
	if tmpl.Tool == "" {
		return "agent: the default"
	}

	out := "agent: " + string(tmpl.Tool)
	if tmpl.Model != "" {
		out += "   model: " + tmpl.Model
	}

	if tmpl.Effort != "" {
		out += "   effort: " + tmpl.Effort
	}

	return out
}

// View implements modal.
func (f *templateForm) View(width, height int) string {
	inner := min(max(width-20, 40), 90)

	title := "New prompt template"
	if f.index >= 0 {
		title = "Edit prompt template"
	}

	label := func(text string, field int) string {
		if f.focus == field {
			return styles.FieldLabelFocused.Render(text)
		}

		return styles.FieldLabel.Render(text)
	}

	rows := []string{
		styles.ModalTitle.Render(title), "",
		label("Name", fieldTemplateName), f.name.View(inner), "",
		label("Agent (optional: "+toolNames()+")", fieldTemplateTool), f.tool.View(inner),
		label("Model (optional; the agent's own name for it)", fieldTemplateModel), f.model.View(inner),
		label("Effort (optional)", fieldTemplateEffort), f.effort.View(inner), "",
		label("Prompt", fieldTemplatePrompt), f.prompt.View(inner),
		styles.CardDetail.Render("placeholders: " + placeholderNames()), "",
		label("Repos", fieldTemplateRepos),
		styles.CardDetail.Render("added to the operation's repos; type part of a name and press enter to complete it"),
		f.repos.View(inner), "",
	}

	if f.err != "" {
		rows = append(rows, styles.CardError.Render(f.err), "")
	}

	enter := "enter newline"
	if f.focus == fieldTemplateRepos {
		enter = "enter complete path"
	}

	rows = append(rows, styles.Footer.Render("tab next field   "+enter+"   ctrl+s save   esc cancel"))

	return center(styles.Modal.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)), width, height)
}

func placeholderNames() string {
	names := make([]string, 0, len(templatePlaceholders))
	for _, p := range templatePlaceholders {
		names = append(names, p.Name)
	}

	return strings.Join(names, " ")
}

// handleTemplateIntent handles the intents the template view and form emit.
func (a *App) handleTemplateIntent(msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case newTemplateMsg:
		a.modal = newTemplateForm(-1, PromptTemplate{}, a.opts.Templates, a.opts.Repos)

		return nil, true
	case editTemplateMsg:
		if m.Index < 0 || m.Index >= len(a.opts.Templates) {
			return nil, true
		}

		a.modal = newTemplateForm(m.Index, a.opts.Templates[m.Index], a.opts.Templates, a.opts.Repos)

		return nil, true
	case deleteTemplateMsg:
		if m.Index < 0 || m.Index >= len(a.opts.Templates) {
			return nil, true
		}

		name := a.opts.Templates[m.Index].Name
		next := append(append([]PromptTemplate{}, a.opts.Templates[:m.Index]...), a.opts.Templates[m.Index+1:]...)
		a.modal = newConfirm("Delete template", fmt.Sprintf("Delete the prompt template %q?", name),
			"delete", true, emit(saveTemplatesMsg{Templates: next, Done: "deleted template " + name}))

		return nil, true
	case submitTemplateMsg:
		return a.submitTemplate(m), true
	case saveTemplatesMsg:
		return a.saveTemplates(m.Templates, m.Done), true
	case templatesSavedMsg:
		if m.Err != nil {
			return emit(toastMsg{text: "saving templates: " + m.Err.Error(), err: true}), true
		}

		a.opts.Templates = m.Templates
		a.templates.SetTemplates(m.Templates)

		return emit(toastMsg{text: m.Done}), true
	}

	return nil, false
}

// submitTemplate adds or replaces a template.
func (a *App) submitTemplate(m submitTemplateMsg) tea.Cmd {
	next := append([]PromptTemplate{}, a.opts.Templates...)
	if m.Index >= 0 && m.Index < len(next) {
		next[m.Index] = m.Template
	} else {
		next = append(next, m.Template)
	}

	return emit(saveTemplatesMsg{Templates: next, Done: "saved template " + m.Template.Name})
}

func (a *App) saveTemplates(templates []PromptTemplate, done string) tea.Cmd {
	save, ctx := a.opts.SaveTemplates, a.ctx()

	return func() tea.Msg {
		if save == nil {
			return templatesSavedMsg{Err: errors.New("saving templates is not available here")}
		}

		return templatesSavedMsg{Templates: templates, Done: done, Err: save(ctx, templates)}
	}
}
