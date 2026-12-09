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
//
// The agent, model and effort are chosen like the mission form's, from the
// catalog the daemon learned, rather than typed, so a template cannot name an
// agent q does not know or a model spelled the way no agent spells it. Each
// also has an empty choice, which leaves the mission form's own pick alone.
type templateForm struct {
	index  int
	name   *textArea
	tool   mission.Tool
	model  string
	effort string
	prompt *textArea
	repos  *repoField
	focus  int
	err    string
	// models is what each agent offers, as the daemon last learned it.
	models map[mission.Tool]mission.ModelSet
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

func newTemplateForm(
	index int, tmpl PromptTemplate, all []PromptTemplate, models map[mission.Tool]mission.ModelSet, scan git.ScanOptions,
) *templateForm {
	f := &templateForm{
		index:  index,
		name:   newTextArea(tmpl.Name, false),
		tool:   tmpl.Tool,
		model:  tmpl.Model,
		effort: tmpl.Effort,
		prompt: newTextArea(tmpl.Prompt, true),
		repos:  newRepoField(tmpl.repos(), scan),
		models: models,
	}

	f.prompt.area.SetHeight(12)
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
		case fieldTemplateModel:
			// Like the mission form, enter opens the full list to type into.
			// It opens even before the catalog is known, since a typed model is
			// kept as written.
			if f.tool != "" {
				return f.showModelPicker(), nil
			}

			f.focusField(f.focus + 1)

			return f, nil
		case fieldTemplateName, fieldTemplateTool, fieldTemplateEffort:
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
		f.cycleTool(msg.String())
	case fieldTemplateModel:
		f.cycleModel(msg.String())
	case fieldTemplateEffort:
		f.cycleEffort(msg.String())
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
	f.prompt.Blur()
	f.repos.Blur()

	switch field {
	case fieldTemplateName:
		_ = f.name.Focus()
	case fieldTemplatePrompt:
		_ = f.prompt.Focus()
	case fieldTemplateRepos:
		_ = f.repos.Focus()
	}
}

// modelSet is what the chosen agent offers.
func (f *templateForm) modelSet() mission.ModelSet { return f.models[f.tool] }

// setModels replaces the catalog behind an open form.
func (f *templateForm) setModels(models map[mission.Tool]mission.ModelSet) {
	f.models = models
	f.clampEffort()
}

// effortModel is the model the effort applies to: the one chosen, or the
// agent's own default when none is, which is what applyTemplate clamps against.
func (f *templateForm) effortModel() string {
	if f.model != "" {
		return f.model
	}

	return f.modelSet().Default
}

// cycleTool steps the agent through none and each agent q knows.
//
// A model or effort means nothing to another agent, so switching drops them.
func (f *templateForm) cycleTool(keyName string) {
	delta, ok := cycleDelta(keyName)
	if !ok {
		return
	}

	values := append([]mission.Tool{""}, mission.Tools...)
	idx := max(slices.Index(values, f.tool), 0)
	n := len(values)

	f.tool = values[((idx+delta)%n+n)%n]
	f.model, f.effort = "", ""
}

// cycleModel steps the model through the agent's default and its catalog.
func (f *templateForm) cycleModel(keyName string) {
	delta, ok := cycleDelta(keyName)
	if !ok || f.tool == "" {
		return
	}

	values := []string{""}
	for _, opt := range f.modelSet().Options {
		values = append(values, opt.Value)
	}

	// A model the catalog does not list cycles from the top, like the board's.
	idx := max(slices.Index(values, f.model), 0)
	n := len(values)

	f.model = values[((idx+delta)%n+n)%n]
	f.clampEffort()
}

// cycleEffort steps the effort through the model's default and its levels.
func (f *templateForm) cycleEffort(keyName string) {
	delta, ok := cycleDelta(keyName)
	if !ok || f.tool == "" {
		return
	}

	f.effort = f.modelSet().NextEffort(f.effortModel(), f.effort, delta)
}

// clampEffort drops an effort the model is known not to take. A model the
// catalog has not listed keeps its effort, since nothing says it is wrong.
func (f *templateForm) clampEffort() {
	set := f.modelSet()
	if _, known := set.Option(f.effortModel()); known && !set.ValidEffort(f.effortModel(), f.effort) {
		f.effort = ""
	}
}

// showModelPicker opens the agent's catalog over the form.
func (f *templateForm) showModelPicker() modal {
	return newModelPicker(f.tool, f.model, f.modelSet().Options, f, func(value string) {
		f.model = value
		f.clampEffort()
	})
}

// toolValue renders the agent choice.
func (f *templateForm) toolValue() string {
	if f.tool == "" {
		return styles.Disabled.Render("the form's own") + styles.CardDetail.Render("  space to cycle")
	}

	if !f.tool.Valid() {
		return string(f.tool) + styles.CardError.Render("  unknown agent")
	}

	return f.tool.Glyph() + " " + f.tool.String()
}

// modelValue renders the model choice.
func (f *templateForm) modelValue() string {
	if f.tool == "" {
		return styles.Disabled.Render("needs an agent")
	}

	set := f.modelSet()

	if f.model == "" {
		hint := "  enter to choose from the full list"
		if len(set.Options) == 0 {
			hint = "  " + catalogHint(f.tool, set) + "; enter to type one"
		}

		return styles.Disabled.Render("the agent's own default") + styles.CardDetail.Render(hint)
	}

	var notes []string

	opt, ok := set.Option(f.model)

	switch {
	case !ok && len(set.Options) > 0:
		notes = append(notes, "not in "+string(f.tool)+"'s list")
	case ok && opt.Detail != "":
		notes = append(notes, opt.Detail)
	}

	if f.model == set.Default {
		notes = append([]string{defaultModelNote}, notes...)
	}

	if len(notes) == 0 {
		return f.model
	}

	return f.model + styles.CardDetail.Render("  "+strings.Join(notes, " · "))
}

// effortValue renders the effort choice.
func (f *templateForm) effortValue() string {
	if f.tool == "" {
		return styles.Disabled.Render("needs an agent")
	}

	if f.effort != "" {
		return f.effort
	}

	if !f.modelSet().SupportsEffort(f.effortModel()) {
		return styles.Disabled.Render("unavailable") + styles.CardDetail.Render("  the model lists no levels")
	}

	return styles.Disabled.Render("the model's own default")
}

// catalogHint explains an empty model list.
func catalogHint(tool mission.Tool, set mission.ModelSet) string {
	if set.Err != "" {
		return string(tool) + " could not be asked; run q doctor"
	}

	return string(tool) + " has not been asked yet"
}

func (f *templateForm) submit() (modal, tea.Cmd) {
	tmpl := PromptTemplate{
		Name:   strings.TrimSpace(f.name.Value()),
		Prompt: strings.TrimRight(f.prompt.Value(), " \n\t"),
		Tool:   f.tool,
		Model:  f.model,
		Effort: f.effort,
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
		label("Agent ", fieldTemplateTool) + "  " + f.toolValue(),
		label("Model ", fieldTemplateModel) + "  " + f.modelValue(),
		label("Effort", fieldTemplateEffort) + "  " + f.effortValue(), "",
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

	switch f.focus {
	case fieldTemplateRepos:
		enter = "enter complete path"
	case fieldTemplateTool, fieldTemplateEffort:
		enter = "space change"
	case fieldTemplateModel:
		enter = "space change   enter full list"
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
		a.modal = newTemplateForm(-1, PromptTemplate{}, a.opts.Templates, a.opts.Models, a.opts.Repos)

		return a.fetchModels(), true
	case editTemplateMsg:
		if m.Index < 0 || m.Index >= len(a.opts.Templates) {
			return nil, true
		}

		a.modal = newTemplateForm(m.Index, a.opts.Templates[m.Index], a.opts.Templates, a.opts.Models, a.opts.Repos)

		return a.fetchModels(), true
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
