package tui

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/tui/styles"
)

// submitMissionMsg carries a completed mission form.
type submitMissionMsg struct {
	// ID is empty when creating.
	ID       mission.MissionID
	Name     string
	Prompt   string
	Tool     mission.Tool
	Model    string
	Effort   string
	PlanMode bool
	// PlanModel and PlanEffort are what the mission plans on. An empty model
	// means it plans on what it implements on.
	PlanTool    mission.Tool
	PlanModel   string
	PlanEffort  string
	OperationID mission.OperationID
	ExtraRepos  []mission.Repo
	// BaseBranches names the branch each repo's worktree is based on, keyed by
	// repo name. Repos it does not mention use their own default branch.
	BaseBranches map[string]string
	// CheckoutBranches names, per repo, an existing branch to check out rather
	// than a new mission branch, e.g. a merge request's source branch.
	CheckoutBranches map[string]string
	// Launch requests that the mission be started immediately after saving.
	Launch bool
	// ReviewOf names the mission to review, for a form opened to request one.
	ReviewOf mission.MissionID
	// Pin is where the mission must run: "local", "remote", or empty for q to
	// decide. HasPin says the form offered the choice, so an edit sends it.
	Pin    string
	HasPin bool
}

// submitOperationMsg carries a completed operation form.
type submitOperationMsg struct {
	// ID is empty when creating.
	ID      mission.OperationID
	Name    string
	Summary string
	Repos   []mission.Repo
}

// missionForm creates or edits a mission.
type missionForm struct {
	id         mission.MissionID
	operations []mission.Operation

	name   *textArea
	prompt *textArea
	repos  *repoField
	// baseBranches is the branch each repo's worktree is cut from, keyed by repo
	// name. The branch modal edits this map in place.
	baseBranches map[string]string
	// checkoutBranches is carried through from a mission started on a merge
	// request; the form shows it but does not edit it.
	checkoutBranches map[string]string

	tool     mission.Tool
	model    string
	effort   string
	planMode bool
	// planModel and planEffort are what the mission plans on, leaving model and
	// effort as what it implements on. An empty planModel means the same pair.
	planTool     mission.Tool
	planModel    string
	planEffort   string
	operationIdx int
	field        int
	err          string
	// models is what each agent offers, as the daemon last learned it. It can be
	// empty — no daemon has reached the agent yet — in which case the form offers
	// the agent's own default and says so.
	models map[mission.Tool]mission.ModelSet
	// launched is true when editing an already-started mission, which fixes the tool
	// and plan mode because both are baked into the running agent's arguments.
	launched bool
	// limits are the agent usage windows currently exhausted, and openedAt is
	// when they were judged.
	//
	// The time is captured once rather than read per render because a form is
	// open for seconds: re-deciding on every keystroke would buy nothing, and a
	// fixed instant is what makes the rendering assertable.
	limits   []mission.Limit
	openedAt time.Time
	// reposLocked covers the launch-in-progress interval before StartedAt is set.
	reposLocked bool
	// reviewOf and reviewName are set on a form that requests a review of
	// another mission. Such a form offers only what a review can choose: who
	// does it, and what to look at.
	reviewOf   mission.MissionID
	reviewName string
	// hosts names this machine and its peer, for the host field. It is nil
	// when q is not paired, and the field is not offered.
	hosts *formHosts
	// pin is the host field's value: one of hostChoices.
	pin string
	// template is the template field, offered when creating a mission.
	template formTemplate
}

// formHosts are the two machines a mission can be pinned to.
type formHosts struct {
	self, peer string
}

// hostChoices are the host field's values in the order it cycles through
// them. They are what the daemon's pin field accepts.
var hostChoices = []string{"", pinLocal, pinRemote}

// The host field's values other than auto.
const (
	pinLocal  = "local"
	pinRemote = "remote"
)

// reviewFields are the fields a review form offers, in tab order. A review has
// its subject's operation, no repositories of its own, and no plan to approve.
var reviewFields = []int{
	fieldMissionName, fieldMissionTool, fieldMissionModel, fieldMissionEffort, fieldMissionPrompt,
}

// newReviewForm builds the form that asks another agent to review source.
//
// It starts on a different agent from the one that did the work, because a
// second opinion from the same one is rarely what is wanted, and with the
// agent focused, because choosing it is the reason the form was opened.
func newReviewForm(source mission.Mission, opts Options, limits []mission.Limit, now time.Time) *missionForm {
	form := newMissionForm(mission.Mission{Name: "Review " + source.Name}, nil, "", opts, limits, now)
	form.reviewOf = source.ID
	form.reviewName = source.Name

	form.tool = opts.Review.Tool
	if form.tool == "" {
		form.tool = source.Tool.Next()
	}

	form.resetModel()

	// The configured model and effort are the configured agent's names, so
	// they are applied only when that is the agent the form starts on.
	if opts.Review.Tool != "" {
		if opts.Review.Model != "" {
			form.model = opts.Review.Model
		}

		if opts.Review.Effort != "" {
			form.effort = opts.Review.Effort
		}
	}

	form.focusField(fieldMissionTool)

	return form
}

// missionFormFields are the form's focusable fields, in tab order.
const (
	fieldMissionName = iota
	fieldMissionTemplate
	fieldMissionOperation
	fieldMissionTool
	fieldMissionModel
	fieldMissionEffort
	fieldMissionPlan
	fieldMissionPlanTool
	fieldMissionPlanModel
	fieldMissionPlanEffort
	fieldMissionHost
	fieldMissionRepos
	fieldMissionPrompt
	fieldMissionCount
)

// newMissionForm builds a mission form. Pass the zero mission to create.
func newMissionForm(
	ms mission.Mission,
	operations []mission.Operation,
	defaultOperation mission.OperationID,
	opts Options,
	limits []mission.Limit,
	now time.Time,
) *missionForm {
	form := &missionForm{
		id:               ms.ID,
		operations:       operations,
		limits:           limits,
		openedAt:         now,
		name:             newTextArea(ms.Name, false),
		prompt:           newTextArea(ms.Prompt, true),
		repos:            newRepoField(ms.ExtraRepos, opts.Repos),
		baseBranches:     maps.Clone(ms.BaseBranches),
		checkoutBranches: maps.Clone(ms.CheckoutBranches),
		tool:             ms.Tool,
		model:            ms.Model,
		effort:           ms.Effort,
		planMode:         ms.PlanMode,
		planTool:         ms.PlanTool,
		planModel:        ms.PlanModel,
		planEffort:       ms.PlanEffort,
		launched:         ms.Launched(),
		reposLocked:      ms.Status != "" && ms.Status != mission.StatusBriefing,
		models:           opts.Models,
		template:         formTemplate{templates: opts.Templates, idx: noTemplate},
	}

	// The branch modal writes into this map directly, so it must exist even for a
	// mission that names no base branches.
	if form.baseBranches == nil {
		form.baseBranches = map[string]string{}
	}

	if form.tool == "" {
		form.tool = opts.DefaultTool
	}

	// A mission being created has no model yet, so it starts on whatever its
	// agent reports as its own. An existing one keeps what it was given, even a
	// model the current catalog no longer lists.
	if ms.ID == "" {
		form.resetModel()
	}

	wanted := ms.OperationID
	if wanted == "" {
		wanted = defaultOperation
	}

	for i, operation := range operations {
		if operation.ID == wanted {
			form.operationIdx = i
		}
	}

	form.prompt.Blur()
	form.repos.Blur()

	return form
}

// Update implements modal.
func (f *missionForm) Update(msg tea.KeyMsg) (modal, tea.Cmd) {
	switch msg.String() {
	case keyEsc:
		return nil, emit(modalDismissed{})
	case keyTab:
		f.moveField(1)

		return f, nil
	case keyShiftTab:
		f.moveField(-1)

		return f, nil
	case keySave:
		return f.submit(false)
	case keyLaunch:
		// Saving and launching in one step, since creating a mission in order to leave
		// it in briefing is the less common intent.
		return f.submit(true)
	case keyBranches:
		if f.reviewOf != "" {
			return f, nil
		}

		return f.showBranches()
	case keyEnter:
		switch {
		case f.field == fieldMissionRepos && !f.reposLocked:
			next, err := f.repos.complete(f, msg)
			f.err = err

			return next, nil
		case f.field == fieldMissionTemplate:
			return f.showTemplatePicker(), nil
		case f.field == fieldMissionModel && !f.launched:
			// The whole point of the model list is choosing by typing, so enter
			// opens it rather than cycling. There is nothing to choose until the
			// catalog has been learned, and the form already says so.
			if len(f.modelSet().Options) > 0 {
				return f.showModelPicker(), nil
			}
		case f.field == fieldMissionPlanModel && !f.launched:
			if len(f.modelSet().Options) > 0 {
				return f.showPlanModelPicker(), nil
			}
		}
	}

	return f.updateField(msg)
}

// updateField routes a keypress to the focused field.
func (f *missionForm) updateField(msg tea.KeyMsg) (modal, tea.Cmd) {
	switch f.field {
	case fieldMissionName:
		f.name.Update(msg)
	case fieldMissionPrompt:
		f.prompt.Update(msg)
	case fieldMissionTemplate:
		f.cycleTemplate(msg.String())
	case fieldMissionOperation:
		f.cycleOperation(msg.String())
	case fieldMissionTool:
		f.cycleTool(msg.String())
	case fieldMissionModel:
		f.cycleModel(msg.String())
	case fieldMissionEffort:
		f.cycleEffort(msg.String())
	case fieldMissionPlan:
		f.togglePlan(msg.String())
	case fieldMissionPlanTool:
		f.cyclePlanTool(msg.String())
	case fieldMissionPlanModel:
		f.cyclePlanModel(msg.String())
	case fieldMissionPlanEffort:
		f.cyclePlanEffort(msg.String())
	case fieldMissionHost:
		f.cycleHost(msg.String())
	case fieldMissionRepos:
		if !f.reposLocked {
			f.repos.Update(msg)
		}
	}

	return f, nil
}

// moveField changes focus, keeping the text fields' cursors in step.
func (f *missionForm) moveField(delta int) {
	if f.reviewOf != "" {
		n := len(reviewFields)
		idx := max(slices.Index(reviewFields, f.field), 0)
		f.focusField(reviewFields[((idx+delta)%n+n)%n])

		return
	}

	next := f.field

	// The planning fields exist only while plan mode is on, so focus steps over
	// them otherwise rather than landing on a row that is not drawn.
	for range fieldMissionCount {
		next = ((next+delta)%fieldMissionCount + fieldMissionCount) % fieldMissionCount

		if !f.hidden(next) {
			break
		}
	}

	f.focusField(next)
}

// hidden reports whether a field is not offered right now.
func (f *missionForm) hidden(field int) bool {
	switch field {
	case fieldMissionPlanTool, fieldMissionPlanModel, fieldMissionPlanEffort:
		return !f.plans()
	case fieldMissionHost:
		return !f.offersHost()
	case fieldMissionTemplate:
		return !f.offersTemplate()
	default:
		return false
	}
}

// offersHost reports whether the form lets the mission be pinned to a host.
//
// Only a paired q has a choice to offer, and only before launch: a running
// mission is moved with send and take, which wait for its turn to end.
func (f *missionForm) offersHost() bool { return f.hosts != nil && !f.launched && f.reviewOf == "" }

// setHosts offers the host field for a paired q, starting on the mission's
// current pin.
func (f *missionForm) setHosts(self, peer mission.HostID, selfName, peerName string, pin mission.HostID) {
	f.hosts = &formHosts{self: selfName, peer: peerName}

	switch pin {
	case self:
		f.pin = pinLocal
	case peer:
		f.pin = pinRemote
	default:
		f.pin = ""
	}
}

// cycleHost steps the host field.
func (f *missionForm) cycleHost(keyName string) {
	delta, ok := cycleDelta(keyName)
	if !ok {
		return
	}

	n := len(hostChoices)
	idx := max(slices.Index(hostChoices, f.pin), 0)
	f.pin = hostChoices[((idx+delta)%n+n)%n]
}

// hostValue renders the host field.
func (f *missionForm) hostValue() string {
	switch f.pin {
	case pinLocal:
		return f.hosts.self + styles.CardDetail.Render("  always here")
	case pinRemote:
		return f.hosts.peer + styles.CardDetail.Render("  always there; this machine can sleep")
	default:
		return "auto" + styles.CardDetail.Render("  here while awake, "+f.hosts.peer+" while not")
	}
}

// plans reports whether the mission will start in plan mode.
func (f *missionForm) plans() bool { return f.planMode && f.tool.SupportsPlanMode() }

func (f *missionForm) focusField(field int) {
	f.field = field

	f.name.Blur()
	f.prompt.Blur()
	f.repos.Blur()

	switch f.field {
	case fieldMissionName:
		_ = f.name.Focus()
	case fieldMissionPrompt:
		_ = f.prompt.Focus()
	case fieldMissionRepos:
		_ = f.repos.Focus()
	}
}

// cycleOperation changes the selected operation.
func (f *missionForm) cycleOperation(keyName string) {
	if len(f.operations) == 0 {
		return
	}

	switch keyName {
	case keyLeft, keyVimLeft, keyUp, keyVimUp:
		f.operationIdx = (f.operationIdx - 1 + len(f.operations)) % len(f.operations)
	case keyRight, keyVimRight, keyDown, keyVimDown, keySpace:
		f.operationIdx = (f.operationIdx + 1) % len(f.operations)
	}
}

// cycleTool changes the agent.
//
// Plan mode is dropped when switching to an agent that does not support it, because
// leaving it set would promise a behavior that cannot happen.
func (f *missionForm) cycleTool(keyName string) {
	if f.launched {
		return
	}

	// The direction is discarded: Tool.Next is the rotation the board already uses.
	if _, ok := cycleDelta(keyName); ok {
		f.tool = f.tool.Next()

		if !f.tool.SupportsPlanMode() {
			f.planMode = false
		}

		// The models one agent offers mean nothing to another, so the choice is
		// re-made from the new agent's own list rather than carried across.
		f.resetModel()
		f.planTool = ""
		f.planModel, f.planEffort = "", ""
	}
}

// cycleModel changes the model.
func (f *missionForm) cycleModel(keyName string) {
	if f.launched {
		return
	}

	delta, ok := cycleDelta(keyName)
	if !ok {
		return
	}

	f.model = f.modelSet().NextModel(f.model, delta)
	f.clampEffort()
}

// cycleEffort changes the reasoning effort.
func (f *missionForm) cycleEffort(keyName string) {
	if f.launched || !f.modelSet().SupportsEffort(f.model) {
		return
	}

	if delta, ok := cycleDelta(keyName); ok {
		f.effort = f.modelSet().NextEffort(f.model, f.effort, delta)
	}
}

// cyclePlanModel changes the model the mission plans on.
//
// The rotation starts with no choice at all, which is how a mission says it
// plans on the model it implements on.
func (f *missionForm) cyclePlanModel(keyName string) {
	if f.launched {
		return
	}

	delta, ok := cycleDelta(keyName)
	if !ok {
		return
	}

	values := []string{""}
	for _, opt := range f.planModelSet().Options {
		values = append(values, opt.Value)
	}

	idx := max(slices.Index(values, f.planModel), 0)
	n := len(values)

	f.planModel = values[((idx+delta)%n+n)%n]
	f.clampPlanEffort()
}

// cyclePlanEffort changes the effort the mission plans with.
func (f *missionForm) cyclePlanEffort(keyName string) {
	if f.launched || !f.planModelSet().SupportsEffort(f.planModel) {
		return
	}

	if delta, ok := cycleDelta(keyName); ok {
		f.planEffort = f.planModelSet().NextEffort(f.planModel, f.planEffort, delta)
	}
}

// clampPlanEffort drops a planning effort the planning model does not accept.
func (f *missionForm) clampPlanEffort() {
	if f.planModel == "" || !f.planModelSet().ValidEffort(f.planModel, f.planEffort) {
		f.planEffort = ""
	}
}

// cycleDelta reads a keypress as a step through a list, or reports that it is
// not one.
func cycleDelta(keyName string) (int, bool) {
	switch keyName {
	case keyLeft, keyVimLeft, keyUp, keyVimUp:
		return -1, true
	case keyRight, keyVimRight, keyDown, keyVimDown, keySpace:
		return 1, true
	}

	return 0, false
}

// modelSet is what the selected agent offers.
func (f *missionForm) modelSet() mission.ModelSet { return f.models[f.tool] }

// setModels replaces the catalog behind an open form, filling in a choice the
// form could not make when it opened because nothing had been fetched yet.
func (f *missionForm) setModels(models map[mission.Tool]mission.ModelSet) {
	f.models = models

	if f.model == "" && !f.launched {
		f.resetModel()
	}

	f.clampEffort()
	f.clampPlanEffort()
}

// resetModel takes the selected agent's own default.
func (f *missionForm) resetModel() {
	set := f.modelSet()
	f.model = set.Default
	f.effort = set.DefaultEffort
	f.clampEffort()
}

// clampEffort drops an effort the selected model does not accept, so switching
// to a model with no effort levels cannot leave a stale one attached to it.
func (f *missionForm) clampEffort() {
	if !f.modelSet().ValidEffort(f.model, f.effort) {
		f.effort = ""
	}
}

// togglePlan flips plan mode when the chosen agent supports it.
func (f *missionForm) togglePlan(keyName string) {
	if f.launched || !f.tool.SupportsPlanMode() {
		return
	}

	if keyName == keySpace || keyName == keyEnter || keyName == keyToggleX {
		f.planMode = !f.planMode
	}
}

// showModelPicker opens the filterable catalog over the form.
func (f *missionForm) showModelPicker() modal {
	return newModelPicker(f.tool, f.model, f.modelSet().Options, f, func(value string) {
		f.model = value
		f.clampEffort()
	})
}

// showPlanModelPicker opens the same catalog to choose what the mission plans
// on.
func (f *missionForm) showPlanModelPicker() modal {
	picker := newModelPicker(f.planningTool(), f.planModel, f.planModelSet().Options, f, func(value string) {
		f.planModel = value
		f.clampPlanEffort()
	})
	picker.title = "Plan model for " + f.planningTool().String()

	return picker
}

// showBranches opens the base branch modal over the form.
//
// The repo list is computed here rather than kept on the form because it moves:
// cycling the operation changes the inherited repos, and the extra repos are
// whatever has been typed so far.
func (f *missionForm) showBranches() (modal, tea.Cmd) {
	if f.reposLocked {
		f.err = "a mission's base branches are fixed once it launches"

		return f, nil
	}

	repos, err := f.repoSet()
	if err != nil {
		f.err = err.Error()

		return f, nil
	}

	if len(repos) == 0 {
		f.err = "this mission has no repositories to base"

		return f, nil
	}

	f.err = ""
	branches := newBranchModal(repos, f.baseBranches, f)

	// Warm every repo's list from local refs, so drilling into one shows
	// something immediately rather than an empty box that fills a moment later.
	cmds := make([]tea.Cmd, 0, len(repos))
	for _, repo := range repos {
		cmds = append(cmds, emit(wantBranchesMsg{Repo: repo}))
	}

	return branches, tea.Batch(cmds...)
}

// repoSet is the mission's effective repositories: its operation's plus its own.
func (f *missionForm) repoSet() ([]mission.Repo, error) {
	if len(f.operations) == 0 {
		return parseRepoLines(f.repos.Value()), nil
	}

	return mission.CombineRepos(f.operations[f.operationIdx].Repos, parseRepoLines(f.repos.Value()))
}

// branchSummaryRow renders the chosen base branches, or nothing when every repo
// is on its default.
//
// It is a display row rather than a focusable field: the picker is a modal, so a
// field would have nothing to do with the keyboard once tabbed to, and adding one
// would mean editing the field enum, the focus switch, and the update routing to
// no benefit.
func (f *missionForm) branchSummaryRow() string {
	repos, err := f.repoSet()
	if err != nil {
		return ""
	}

	var rows []string

	if summary := branchSummary(repos, f.baseBranches); summary != "" {
		rows = append(rows, styles.FieldLabel.Render("Base branches")+"  "+summary)
	}

	if summary := branchSummary(repos, f.checkoutBranches); summary != "" {
		rows = append(rows, styles.FieldLabel.Render("Checkout")+"  "+summary)
	}

	return strings.Join(rows, "\n")
}

// submit validates and emits the form.
func (f *missionForm) submit(launch bool) (modal, tea.Cmd) {
	name := strings.TrimSpace(f.name.Value())
	if name == "" {
		f.err = "a mission needs a name"
		f.focusField(fieldMissionName)

		return f, nil
	}

	// A review is briefed by q. What is typed here only narrows it, so both
	// keys do the same thing and an empty focus is fine.
	if f.reviewOf != "" {
		return nil, emit(submitMissionMsg{
			Name:     name,
			Prompt:   f.prompt.Value(),
			Tool:     f.tool,
			Model:    f.model,
			Effort:   f.effort,
			ReviewOf: f.reviewOf,
		})
	}

	if strings.TrimSpace(f.prompt.Value()) == "" {
		f.err = "a mission needs a prompt: it is what the agent is told to do"
		f.focusField(fieldMissionPrompt)

		return f, nil
	}

	if len(f.operations) == 0 {
		f.err = "create an operation first; a mission belongs to one"

		return f, nil
	}

	if !f.reposLocked {
		line := firstUncompletedRepo(f.repos.Value())
		if line != "" {
			f.err = strconv.Quote(line) + " is not a full path: press enter on that line to complete it"
			f.focusField(fieldMissionRepos)

			return f, nil
		}
	}

	// Planning settings are sent only for a mission that plans, so turning
	// plan mode off does not leave a model behind to surprise whoever turns it
	// back on.
	var planTool mission.Tool
	var planModel, planEffort string
	if f.plans() {
		planTool = f.planTool
		planModel, planEffort = f.planModel, f.planEffort
	}

	return nil, emit(submitMissionMsg{
		ID:               f.id,
		Name:             name,
		Prompt:           f.prompt.Value(),
		Tool:             f.tool,
		Model:            f.model,
		Effort:           f.effort,
		PlanMode:         f.plans(),
		PlanTool:         planTool,
		PlanModel:        planModel,
		PlanEffort:       planEffort,
		OperationID:      f.operations[f.operationIdx].ID,
		ExtraRepos:       parseRepoLines(f.repos.Value()),
		BaseBranches:     f.baseBranches,
		CheckoutBranches: f.checkoutBranches,
		Launch:           launch,
		Pin:              f.pin,
		HasPin:           f.offersHost(),
	})
}

// View implements modal.
func (f *missionForm) View(width, height int) string {
	inner := min(max(width-20, 40), 90)

	if f.reviewOf != "" {
		return f.reviewView(inner, width, height)
	}

	title := "New mission"
	if f.id != "" {
		title = "Edit mission"
	}

	rows := []string{
		styles.ModalTitle.Render(title),
		"",
		f.label("Name", fieldMissionName),
		f.name.View(inner),
		"",
	}

	if f.offersTemplate() {
		rows = append(rows, f.label("Template", fieldMissionTemplate)+"   "+f.templateValue())
	}

	rows = append(rows,
		f.label("Operation", fieldMissionOperation)+"  "+f.operationValue(),
		f.label("Agent", fieldMissionTool)+"   "+f.toolValue()+f.toolWarning(),
		f.label("Model", fieldMissionModel)+"   "+f.modelValue(),
	)

	if f.field == fieldMissionModel && !f.launched && len(f.modelSet().Options) > 0 {
		rows = append(rows, styles.CardDetail.Render("  enter to choose from the full list"))
	}

	rows = append(rows,
		f.label("Effort", fieldMissionEffort)+"  "+f.effortValue(),
		f.label("Plan mode", fieldMissionPlan)+" "+f.planValue(),
	)

	if f.plans() {
		rows = append(rows,
			f.label("Plan agent", fieldMissionPlanTool)+" "+string(f.planningTool()),
			f.label("Plan model", fieldMissionPlanModel)+" "+f.planModelValue(),
			f.label("Plan effort", fieldMissionPlanEffort)+" "+f.planEffortValue(),
		)

		if f.field == fieldMissionPlanModel && !f.launched && len(f.planModelSet().Options) > 0 {
			rows = append(rows, styles.CardDetail.Render("  enter to choose from the full list"))
		}
	}

	if f.offersHost() {
		rows = append(rows, f.label("Runs on", fieldMissionHost)+"   "+f.hostValue())
	}

	rows = append(rows,
		"",
		f.label("Additional repos", fieldMissionRepos),
		f.repoHelp(),
		f.repos.View(inner),
	)

	// The summary sits with the repos it qualifies rather than at the end of the
	// form, since a base branch only means anything against a repository.
	if summary := f.branchSummaryRow(); summary != "" {
		rows = append(rows, summary)
	}

	rows = append(rows,
		"",
		f.label("Prompt", fieldMissionPrompt),
		f.prompt.View(inner),
	)

	if f.err != "" {
		rows = append(rows, "", styles.CardError.Render(f.err))
	}

	footer := "tab field   space change   ctrl+g branches   " +
		"ctrl+s save   ctrl+r save and launch   esc cancel"
	if f.field == fieldMissionRepos && !f.reposLocked {
		footer = "enter complete path   " + footer
	}

	rows = append(rows, "", styles.Footer.Render(footer))

	return center(styles.Modal.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)), width, height)
}

// reviewView draws the form as a request for a review.
func (f *missionForm) reviewView(inner, width, height int) string {
	rows := []string{
		styles.ModalTitle.Render("Review " + f.reviewName),
		styles.CardDetail.Render("  another agent reads the work and its transcript, and reports back"),
		"",
		f.label("Name", fieldMissionName),
		f.name.View(inner),
		"",
		f.label("Agent", fieldMissionTool) + "   " + f.toolValue() + f.toolWarning(),
		f.label("Model", fieldMissionModel) + "   " + f.modelValue(),
	}

	if f.field == fieldMissionModel && len(f.modelSet().Options) > 0 {
		rows = append(rows, styles.CardDetail.Render("  enter to choose from the full list"))
	}

	rows = append(rows,
		f.label("Effort", fieldMissionEffort)+"  "+f.effortValue(),
		"",
		f.label("Focus", fieldMissionPrompt),
		styles.CardDetail.Render("  optional: anything in particular to look at"),
		f.prompt.View(inner),
	)

	if f.err != "" {
		rows = append(rows, "", styles.CardError.Render(f.err))
	}

	rows = append(rows, "", styles.Footer.Render("tab field   space change   ctrl+s start review   esc cancel"))

	return center(styles.Modal.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)), width, height)
}

func (f *missionForm) repoHelp() string {
	if f.reposLocked {
		return styles.CardDetail.Render("  fixed once launched")
	}

	return styles.CardDetail.Render("  added to the operation repos; type a name and press enter")
}

// label renders a field label, highlighted when focused.
func (f *missionForm) label(text string, field int) string {
	if f.field == field {
		return styles.FieldLabelFocused.Render("▸ " + text)
	}

	return styles.FieldLabel.Render("  " + text)
}

// operationValue renders the selected operation with its stripe color.
func (f *missionForm) operationValue() string {
	if len(f.operations) == 0 {
		return styles.CardError.Render("no operations yet")
	}

	operation := f.operations[f.operationIdx]

	return lipgloss.NewStyle().Foreground(styles.OperationColor(operation.ColorIdx)).Render("█ ") + operation.Name
}

// toolValue renders the agent choice.
func (f *missionForm) toolValue() string {
	value := f.tool.Glyph() + " " + f.tool.String()
	if f.launched {
		return value + styles.CardDetail.Render("  (fixed once launched)")
	}

	return value
}

// toolWarningIndent aligns a warning under the agent value rather than under
// its label: "  Agent" plus the three spaces the row separates them with.
const toolWarningIndent = "          "

// toolWarning renders a second line under the agent when that agent's usage
// window is currently exhausted, or "" when it is not.
//
// It warns rather than blocks. q cannot see the account's real quota — all it
// knows is that a request was refused and when the window it named reopens —
// and refusing to start work on the strength of a reading that indirect would
// be worse than being wrong about it out loud.
func (f *missionForm) toolWarning() string {
	limit, ok := f.limit()
	if !ok {
		return ""
	}

	return "\n" + toolWarningIndent + styles.FieldWarning.Render("⚠ "+limit.Describe())
}

// limit returns the exhausted window for the selected agent, if it has one.
func (f *missionForm) limit() (mission.Limit, bool) {
	for _, l := range f.limits {
		if l.Tool == f.tool && l.Live(f.openedAt) {
			return l, true
		}
	}

	return mission.Limit{}, false
}

// defaultModelNote marks the agent's own default model beside its name.
const defaultModelNote = "default"

// modelValue renders the model choice, with the agent's own description beside it.
func (f *missionForm) modelValue() string {
	set := f.modelSet()

	if f.model == "" {
		if len(set.Options) == 0 {
			return styles.Disabled.Render("the agent's own default") +
				styles.CardDetail.Render("  "+f.catalogHint())
		}

		return styles.Disabled.Render("the agent's own default")
	}

	value := f.model

	if f.launched {
		return value + styles.CardDetail.Render("  (fixed once launched)")
	}

	var notes []string

	if f.model == set.Default {
		notes = append(notes, defaultModelNote)
	}

	if opt, ok := set.Option(f.model); ok && opt.Detail != "" {
		notes = append(notes, opt.Detail)
	} else if !ok {
		// A model the catalog does not list is still launched as written, so the
		// form says it is unrecognized rather than quietly correcting it.
		notes = append(notes, "not in "+string(f.tool)+"'s list")
	}

	if len(notes) == 0 {
		return value
	}

	return value + styles.CardDetail.Render("  "+strings.Join(notes, " · "))
}

// catalogHint explains an empty model list, which is a reachability problem
// rather than an agent that offers nothing.
func (f *missionForm) catalogHint() string {
	if f.modelSet().Err != "" {
		return string(f.tool) + " could not be asked; run q doctor"
	}

	return string(f.tool) + " has not been asked yet"
}

// effortValue renders the effort choice, explaining when it is unavailable.
func (f *missionForm) effortValue() string {
	set := f.modelSet()

	if !set.SupportsEffort(f.model) {
		return styles.Disabled.Render("unavailable") +
			styles.CardDetail.Render("  "+f.effortHint(set))
	}

	if f.effort == "" {
		return styles.Disabled.Render("the model's own default")
	}

	value := f.effort
	if f.launched {
		return value + styles.CardDetail.Render("  (fixed once launched)")
	}

	return value
}

// effortHint explains why no effort can be chosen.
//
// "this model takes none" and "q could not ask" are different facts and the
// difference matters: the first is settled, the second is a board that will
// answer differently once the agent is reachable.
func (f *missionForm) effortHint(set mission.ModelSet) string {
	switch {
	case f.model == "":
		return "pick a model first"
	case set.Err != "":
		return string(f.tool) + " could not be asked which efforts it takes"
	default:
		return "this model takes no effort setting"
	}
}

// planValue renders the plan-mode choice, explaining when it is unavailable.
func (f *missionForm) planValue() string {
	if !f.tool.SupportsPlanMode() {
		return styles.Disabled.Render("unavailable") +
			styles.CardDetail.Render("  "+f.planUnavailableReason())
	}

	if f.planMode {
		return "[x] plan first, then stop for approval"
	}

	return "[ ] off"
}

// planModelValue renders what the mission plans on.
func (f *missionForm) planModelValue() string {
	if f.planModel == "" {
		if f.planningTool() != f.tool {
			return styles.Disabled.Render("planning agent default")
		}
		return styles.Disabled.Render("same as the model above") +
			styles.CardDetail.Render("  the model above implements the approved plan")
	}

	if f.launched {
		return f.planModel + styles.CardDetail.Render("  (fixed once launched)")
	}

	if _, ok := f.planModelSet().Option(f.planModel); !ok {
		return f.planModel + styles.CardDetail.Render("  not in "+string(f.planningTool())+"'s list")
	}

	return f.planModel
}

// planEffortValue renders the effort the mission plans with.
func (f *missionForm) planEffortValue() string {
	switch {
	case f.planModel == "":
		if f.planningTool() != f.tool {
			return styles.Disabled.Render("planning agent default")
		}
		return styles.Disabled.Render("same as the effort above")
	case !f.planModelSet().SupportsEffort(f.planModel):
		return styles.Disabled.Render("unavailable") +
			styles.CardDetail.Render("  this model takes no effort setting")
	case f.planEffort == "":
		return styles.Disabled.Render("the model's own default")
	default:
		return f.planEffort
	}
}

func (f *missionForm) planUnavailableReason() string {
	switch f.tool {
	case mission.ToolAgy:
		return "agy plan mode is not supported in q"
	default:
		return string(f.tool) + " has no plan mode"
	}
}

// operationForm creates or edits an operation.
type operationForm struct {
	id mission.OperationID

	name    *textArea
	summary *textArea
	repos   *repoField
	field   int
	err     string
}

// operationForm fields, in tab order.
const (
	fieldOperationName = iota
	fieldOperationSummary
	fieldOperationRepos
	fieldOperationCount
)

// newOperationForm builds an operation form. Pass the zero operation to create.
func newOperationForm(operation mission.Operation, opts Options) *operationForm {
	form := &operationForm{
		id:      operation.ID,
		name:    newTextArea(operation.Name, false),
		summary: newTextArea(operation.Summary, true),
		repos:   newRepoField(operation.Repos, opts.Repos),
	}

	form.summary.Blur()
	form.repos.Blur()

	return form
}

// Update implements modal.
func (f *operationForm) Update(msg tea.KeyMsg) (modal, tea.Cmd) {
	switch msg.String() {
	case keyEsc:
		return nil, emit(modalDismissed{})
	case keyTab:
		f.moveField(1)

		return f, nil
	case keyShiftTab:
		f.moveField(-1)

		return f, nil
	case keySave:
		return f.submit()
	case keyEnter:
		if f.field == fieldOperationRepos {
			next, err := f.repos.complete(f, msg)
			f.err = err

			return next, nil
		}
	}

	switch f.field {
	case fieldOperationName:
		f.name.Update(msg)
	case fieldOperationSummary:
		f.summary.Update(msg)
	case fieldOperationRepos:
		f.repos.Update(msg)
	}

	return f, nil
}

// moveField changes focus.
func (f *operationForm) moveField(delta int) {
	f.focusField(((f.field+delta)%fieldOperationCount + fieldOperationCount) % fieldOperationCount)
}

// focusField gives one field the cursor.
func (f *operationForm) focusField(field int) {
	f.field = field

	f.name.Blur()
	f.summary.Blur()
	f.repos.Blur()

	switch f.field {
	case fieldOperationName:
		_ = f.name.Focus()
	case fieldOperationSummary:
		_ = f.summary.Focus()
	case fieldOperationRepos:
		_ = f.repos.Focus()
	}
}

// submit validates and emits the form.
func (f *operationForm) submit() (modal, tea.Cmd) {
	name := strings.TrimSpace(f.name.Value())
	if name == "" {
		f.err = "an operation needs a name"
		f.focusField(fieldOperationName)

		return f, nil
	}

	// A line that was never completed is a typo, not a repo. Saving it would store a
	// path the daemon cannot resolve and defer the failure to the first launch.
	if line := firstUncompletedRepo(f.repos.Value()); line != "" {
		f.err = strconv.Quote(line) + " is not a full path: press enter on that line to complete it"
		f.focusField(fieldOperationRepos)

		return f, nil
	}

	return nil, emit(submitOperationMsg{
		ID:      f.id,
		Name:    name,
		Summary: f.summary.Value(),
		Repos:   parseRepoLines(f.repos.Value()),
	})
}

// View implements modal.
func (f *operationForm) View(width, height int) string {
	inner := min(max(width-20, 40), 90)

	title := "New operation"
	if f.id != "" {
		title = "Edit operation"
	}

	rows := []string{
		styles.ModalTitle.Render(title),
		"",
		f.label("Name", fieldOperationName),
		f.name.View(inner),
		"",
		f.label("Summary", fieldOperationSummary),
		styles.CardDetail.Render("  handed to every agent on this operation"),
		f.summary.View(inner),
		"",
		f.label("Repos", fieldOperationRepos),
		styles.CardDetail.Render("  one per line: type part of a name and press enter to complete it"),
		styles.CardDetail.Render("  searched: " + strings.Join(f.repos.displayRoots(), ", ")),
		f.repos.View(inner),
	}

	if f.err != "" {
		rows = append(rows, "", styles.CardError.Render(f.err))
	}

	footer := "tab field   ctrl+s save   esc cancel"
	if f.field == fieldOperationRepos {
		footer = "enter complete path   " + footer
	}

	rows = append(rows, "", styles.Footer.Render(footer))

	return center(styles.Modal.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)), width, height)
}

// label renders a field label, highlighted when focused.
func (f *operationForm) label(text string, field int) string {
	if f.field == field {
		return styles.FieldLabelFocused.Render("▸ " + text)
	}

	return styles.FieldLabel.Render("  " + text)
}

// toCreateOperationRequest converts the form message into an API request.
func (m submitOperationMsg) toCreateOperationRequest() api.CreateOperationRequest {
	return api.CreateOperationRequest{Name: m.Name, Summary: m.Summary, Repos: m.Repos}
}

// toUpdateOperationRequest converts the form message into an API patch.
func (m submitOperationMsg) toUpdateOperationRequest() api.UpdateOperationRequest {
	return api.UpdateOperationRequest{Name: &m.Name, Summary: &m.Summary, Repos: &m.Repos}
}

func (f *missionForm) planningTool() mission.Tool {
	if f.planTool != "" {
		return f.planTool
	}
	return f.tool
}
func (f *missionForm) planModelSet() mission.ModelSet { return f.models[f.planningTool()] }
func (f *missionForm) cyclePlanTool(key string) {
	if f.launched || (f.tool != mission.ToolClaude && f.tool != mission.ToolCodex) {
		return
	}
	if _, ok := cycleDelta(key); !ok {
		return
	}
	switch {
	case f.planTool != "":
		f.planTool = ""
	case f.tool == mission.ToolClaude:
		f.planTool = mission.ToolCodex
	default:
		f.planTool = mission.ToolClaude
	}
	f.planModel = ""
	f.planEffort = ""
}
