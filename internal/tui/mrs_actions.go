package tui

import (
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/git"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/tui/styles"
)

type (
	// mrOperationPickedMsg carries the operation chosen for a mission on an MR.
	mrOperationPickedMsg struct {
		MR          gitlab.MR
		OperationID mission.OperationID
	}
	// mrTemplatePickedMsg carries the prompt template chosen for a mission on
	// an MR. Template is blankTemplateKey for an empty prompt.
	mrTemplatePickedMsg struct {
		MR          gitlab.MR
		OperationID mission.OperationID
		Template    string
	}
	// mrActionDoneMsg reports a finished MR action and the board after it.
	mrActionDoneMsg struct {
		State *api.GitLabState
		Text  string
		Err   bool
	}
	// gitlabSavedMsg reports the add-instance form's outcome.
	gitlabSavedMsg struct {
		Name string
		Err  error
	}
)

// handleMRIntent handles the intents the MR board emits.
func (a *App) handleMRIntent(msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case gitlabStateMsg:
		a.mrs.SetState(m.State)

		return nil, true
	case openMRMsg:
		return openURL(m.MR.WebURL), true
	case mrMissionMsg:
		return a.pickOperationForMR(m.MR), true
	case mrOperationPickedMsg:
		a.pickTemplateForMR(m.MR, m.OperationID)

		return nil, true
	case mrTemplatePickedMsg:
		return a.showMRMissionForm(m.MR, m.OperationID, a.templatePrompt(m.Template, m.MR)), true
	case closeMRMsg:
		a.modal = newConfirm("Close merge request",
			fmt.Sprintf("Are you sure you want to close %q?\n\n%s", m.MR.Title, styles.CardDetail.Render(m.MR.Ref())),
			"close", true, a.closeMR(m.MR))

		return nil, true
	case draftMRMsg:
		if m.MR.Draft {
			return emit(toastMsg{text: m.MR.Ref() + " is already a draft"}), true
		}

		a.modal = newConfirm("Mark as draft",
			fmt.Sprintf("Are you sure you want to set %q to draft?\n\n%s", m.MR.Title, styles.CardDetail.Render(m.MR.Ref())),
			"mark draft", false, a.draftMR(m.MR))

		return nil, true
	case mrActionDoneMsg:
		if m.State != nil {
			a.mrs.SetState(*m.State)
		}

		return emit(toastMsg{text: m.Text, err: m.Err}), true
	case refreshGitLabMsg:
		return a.refreshGitLab(), true
	case mrFilterPromptMsg:
		return a.showMRFilter(), true
	case setMRFilterMsg:
		a.mrs.SetFilter(m.Project)

		return nil, true
	case gitlabStatsMsg:
		a.modal = newHelp(gitlabStatsBody(a.mrs.State(), time.Now()))

		return nil, true
	case addGitLabMsg:
		if a.opts.SaveGitLabInstance == nil {
			return emit(toastMsg{text: "adding GitLab instances is not available here", err: true}), true
		}

		a.modal = newGitLabForm()

		return nil, true
	case submitGitLabMsg:
		return a.saveGitLab(m.Instance), true
	case gitlabSavedMsg:
		if m.Err != nil {
			return emit(toastMsg{text: m.Err.Error(), err: true}), true
		}

		// Saving restarted the daemon, which listens on a new port with a new
		// token. Reconnecting re-reads its handle, and the stream's opening
		// snapshot brings the MR board with it.
		return tea.Batch(a.handleReconnect(), emit(toastMsg{text: "added GitLab instance " + m.Name})), true
	}

	return nil, false
}

// fetchGitLab loads the MR board from the daemon. A failure is silent: the
// board says it is loading, and the next event fills it in.
func (a *App) fetchGitLab() tea.Cmd {
	return func() tea.Msg {
		state, err := a.client.GitLab(a.ctx())
		if err != nil {
			return nil
		}

		return gitlabStateMsg{State: state}
	}
}

func (a *App) refreshGitLab() tea.Cmd {
	return func() tea.Msg {
		if err := a.client.RefreshGitLab(a.ctx(), ""); err != nil {
			return toastMsg{text: "refresh: " + err.Error(), err: true}
		}

		return toastMsg{text: "refreshing merge requests…"}
	}
}

func mrRequest(mr gitlab.MR) api.GitLabMRRequest {
	return api.GitLabMRRequest{Instance: mr.Instance, Project: mr.Project, IID: mr.IID}
}

func (a *App) closeMR(mr gitlab.MR) tea.Cmd {
	return func() tea.Msg {
		state, err := a.client.CloseMR(a.ctx(), mrRequest(mr))
		if err != nil {
			return mrActionDoneMsg{Text: "closing " + mr.Ref() + ": " + err.Error(), Err: true}
		}

		return mrActionDoneMsg{State: &state, Text: "closed " + mr.Ref()}
	}
}

func (a *App) draftMR(mr gitlab.MR) tea.Cmd {
	return func() tea.Msg {
		state, err := a.client.DraftMR(a.ctx(), mrRequest(mr))
		if err != nil {
			return mrActionDoneMsg{Text: "marking " + mr.Ref() + " draft: " + err.Error(), Err: true}
		}

		return mrActionDoneMsg{State: &state, Text: mr.Ref() + " is now a draft"}
	}
}

func (a *App) saveGitLab(inst GitLabInstance) tea.Cmd {
	save, ctx := a.opts.SaveGitLabInstance, a.ctx()

	return func() tea.Msg {
		return gitlabSavedMsg{Name: inst.Name, Err: save(ctx, inst)}
	}
}

// openURL opens url in the default browser without waiting for it. It serves
// both MR links and notifications, whose URLs the daemon admits only as http(s).
func openURL(url string) tea.Cmd {
	return func() tea.Msg {
		if url == "" {
			return toastMsg{text: "nothing to open: no URL", err: true}
		}

		opener := "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}

		// #nosec G204 -- the URL is GitLab's own web URL for the MR.
		cmd := exec.Command(opener, url)
		if err := cmd.Start(); err != nil {
			return toastMsg{text: "opening browser: " + err.Error(), err: true}
		}

		go func() { _ = cmd.Wait() }()

		return nil
	}
}

// pickOperationForMR asks which operation a mission on the MR belongs to.
func (a *App) pickOperationForMR(mr gitlab.MR) tea.Cmd {
	if len(a.snapshot.Operations) == 0 {
		return emit(toastMsg{text: "create an operation first; a mission belongs to one", err: true})
	}

	if mr.LocalPath == "" {
		return emit(toastMsg{text: "no local checkout of " + mr.Project + " under the configured repo roots", err: true})
	}

	items := make([]listItem, 0, len(a.snapshot.Operations))
	for _, op := range a.snapshot.Operations {
		items = append(items, listItem{
			Key: string(op.ID), Label: op.Name, Detail: reposLabel(op),
			ColorIdx: op.ColorIdx, Colored: true,
		})
	}

	a.modal = newList("Operation for "+mr.Ref(), "the MR's repo is added if the operation lacks it", items,
		func(id string) tea.Cmd {
			return emit(mrOperationPickedMsg{MR: mr, OperationID: mission.OperationID(id)})
		})

	return nil
}

// reposLabel lists an operation's repositories by name.
func reposLabel(op mission.Operation) string {
	names := make([]string, 0, len(op.Repos))
	for _, r := range op.Repos {
		names = append(names, r.Name)
	}

	return strings.Join(names, ", ")
}

// pickTemplateForMR asks which prompt template a mission on the MR starts
// from. Blank is always first, so a board with no templates still asks, and
// says where to define them.
func (a *App) pickTemplateForMR(mr gitlab.MR, id mission.OperationID) {
	items := make([]listItem, 0, len(a.opts.Templates)+1)
	items = append(items, listItem{Key: blankTemplateKey, Label: "blank", Detail: "start with an empty prompt"})

	for _, tmpl := range a.opts.Templates {
		items = append(items, listItem{Key: tmpl.Name, Label: tmpl.Name, Detail: firstLine(tmpl.Prompt)})
	}

	hint := "define templates on the Templates tab (P)"
	if len(a.opts.Templates) > 0 {
		hint = "the prompt starts from this template"
	}

	a.modal = newList("Prompt for "+mr.Ref(), hint, items, func(key string) tea.Cmd {
		return emit(mrTemplatePickedMsg{MR: mr, OperationID: id, Template: key})
	})
}

// templatePrompt expands the named template for an MR. Blank, or a template
// deleted while the picker was open, gives an empty prompt.
func (a *App) templatePrompt(name string, mr gitlab.MR) string {
	if name == blankTemplateKey {
		return ""
	}

	for _, tmpl := range a.opts.Templates {
		if tmpl.Name == name {
			return expandTemplate(tmpl.Prompt, mr)
		}
	}

	return ""
}

// showMRMissionForm opens the new-mission form prefilled for an MR.
func (a *App) showMRMissionForm(mr gitlab.MR, id mission.OperationID, prompt string) tea.Cmd {
	op, ok := a.snapshot.Operation(id)
	if !ok {
		return emit(toastMsg{text: "that operation no longer exists", err: true})
	}

	ms, note, err := missionForMR(mr, op, prompt)
	if err != nil {
		return emit(toastMsg{text: err.Error(), err: true})
	}

	cmd := a.showMissionForm(ms)
	if note != "" {
		return tea.Batch(cmd, emit(toastMsg{text: note}))
	}

	return cmd
}

// missionForMR builds the mission a form should open with for an MR.
//
// The MR's repository is added as an extra repo only when the operation does not
// already have it, matched by checkout path or by origin, and its worktree checks
// out the MR's source branch so pushing it updates the MR. An MR from a fork
// cannot be checked out from origin, so its mission branches from the target
// instead and note says so.
func missionForMR(mr gitlab.MR, op mission.Operation, prompt string) (mission.Mission, string, error) {
	if mr.LocalPath == "" {
		return mission.Mission{}, "", fmt.Errorf("no local checkout of %s under the configured repo roots", mr.Project)
	}

	origins := map[string]bool{}
	for _, remote := range []string{mr.SSHURL, mr.HTTPURL} {
		if remote != "" {
			origins[git.NormalizeURL(remote)] = true
		}
	}

	ms := mission.Mission{
		OperationID: op.ID,
		Name:        mrMissionName(mr),
		Prompt:      prompt,
	}

	name := ""

	for _, repo := range op.Repos {
		if filepath.Clean(repo.Path) == filepath.Clean(mr.LocalPath) || (repo.URL != "" && origins[repo.URL]) {
			name = repo.Name

			break
		}
	}

	if name == "" {
		name = filepath.Base(mr.LocalPath)

		for _, repo := range op.Repos {
			if repo.Name == name {
				return mission.Mission{}, "", fmt.Errorf(
					"operation %s already has a repo named %s at %s; add %s to it by hand", op.Name, name, repo.Path, mr.LocalPath)
			}
		}

		ms.ExtraRepos = []mission.Repo{{Name: name, Path: mr.LocalPath}}
	}

	if mr.Fork() {
		ms.BaseBranches = map[string]string{name: mr.TargetBranch}

		return ms, mr.Ref() + " is from a fork, so the mission branches from " + mr.TargetBranch, nil
	}

	ms.CheckoutBranches = map[string]string{name: mr.SourceBranch}

	return ms, "", nil
}

// mrMissionName names a mission on an MR by its number and repository. The
// MR's own title is left out: it often repeats the number already.
func mrMissionName(mr gitlab.MR) string {
	return fmt.Sprintf("!%d %s", mr.IID, path.Base(mr.Project))
}

// gitlabStatsBody renders every instance's refresh statistics.
func gitlabStatsBody(state api.GitLabState, now time.Time) string {
	if len(state.Instances) == 0 {
		return "No GitLab instance is configured. Press a on the MRs tab to add one."
	}

	rows := []string{styles.ModalTitle.Render("GitLab refresh stats"), ""}

	for _, inst := range state.Instances {
		st := inst.Stats
		rows = append(rows,
			styles.FieldLabelFocused.Render(inst.Name)+"  "+styles.CardDetail.Render(inst.URL),
			fmt.Sprintf("  every %-8s runs %d   failures %d   user %s", shortDuration(inst.Refresh), st.Runs, st.Failures, inst.User),
			fmt.Sprintf("  last %-9s avg %-9s p50 %-9s p95 %-9s max %s   (%d samples)",
				roundDuration(st.LastDuration), roundDuration(st.Avg), roundDuration(st.P50),
				roundDuration(st.P95), roundDuration(st.Max), st.Samples),
		)

		if !st.LastSuccess.IsZero() {
			rows = append(rows, "  last success "+shortDuration(now.Sub(st.LastSuccess))+" ago")
		}

		if st.LastError != "" {
			rows = append(rows, styles.CardError.Render("  last error: "+st.LastError))
		}

		rows = append(rows, "")
	}

	rows = append(rows, styles.CardDetail.Render("Set gitlab.instances[].refresh in the config to change an interval."))

	return strings.Join(rows, "\n")
}

// submitGitLabMsg carries a completed add-instance form.
type submitGitLabMsg struct{ Instance GitLabInstance }

// gitlabForm collects a new GitLab instance.
type gitlabForm struct {
	fields []*textArea
	labels []string
	focus  int
	err    string
}

func newGitLabForm() *gitlabForm {
	f := &gitlabForm{
		fields: []*textArea{
			newTextArea("", false),
			newTextArea("https://", false),
			newTextArea(gitlab.DefaultRefresh.String(), false),
			newTextArea("", false),
		},
		labels: []string{"Name (alias shown on cards)", "URL", "Refresh interval", "Token env var (optional; glab's token otherwise)"},
	}

	for _, field := range f.fields[1:] {
		field.Blur()
	}

	f.fields[0].Focus()

	return f
}

// Update implements modal.
func (f *gitlabForm) Update(msg tea.KeyMsg) (modal, tea.Cmd) {
	switch msg.String() {
	case keyEsc:
		return nil, emit(modalDismissed{})
	case keyTab, keyDown:
		f.move(1)

		return f, nil
	case keyShiftTab, keyUp:
		f.move(-1)

		return f, nil
	case keySave:
		return f.submit()
	case keyEnter:
		if f.focus == len(f.fields)-1 {
			return f.submit()
		}

		f.move(1)

		return f, nil
	}

	f.fields[f.focus].Update(msg)

	return f, nil
}

func (f *gitlabForm) move(delta int) {
	f.fields[f.focus].Blur()
	f.focus = (f.focus + delta + len(f.fields)) % len(f.fields)
	f.fields[f.focus].Focus()
}

func (f *gitlabForm) submit() (modal, tea.Cmd) {
	inst, err := f.instance()
	if err != nil {
		f.err = err.Error()

		return f, nil
	}

	return nil, emit(submitGitLabMsg{Instance: inst})
}

func (f *gitlabForm) instance() (GitLabInstance, error) {
	inst := GitLabInstance{
		Name:     strings.TrimSpace(f.fields[0].Value()),
		URL:      strings.TrimSpace(f.fields[1].Value()),
		TokenEnv: strings.TrimSpace(f.fields[3].Value()),
	}

	if inst.Name == "" {
		return inst, errors.New("an instance needs a name")
	}

	if inst.URL == "" || inst.URL == "https://" {
		return inst, errors.New("an instance needs a URL")
	}

	refresh := strings.TrimSpace(f.fields[2].Value())
	if refresh == "" {
		inst.Refresh = gitlab.DefaultRefresh

		return inst, nil
	}

	d, err := time.ParseDuration(refresh)
	if err != nil || d < time.Minute {
		return inst, fmt.Errorf("refresh must be a duration of at least 1m, e.g. 5m")
	}

	inst.Refresh = d

	return inst, nil
}

// View implements modal.
func (f *gitlabForm) View(width, height int) string {
	inner := min(max(width-20, 40), 70)
	rows := []string{styles.ModalTitle.Render("Add GitLab instance"), ""}

	for i, field := range f.fields {
		label := styles.FieldLabel
		if i == f.focus {
			label = styles.FieldLabelFocused
		}

		rows = append(rows, label.Render(f.labels[i]), field.View(inner), "")
	}

	if f.err != "" {
		rows = append(rows, styles.CardError.Render(f.err), "")
	}

	rows = append(rows, styles.Footer.Render("tab next   ctrl+s save   esc cancel"),
		styles.CardDetail.Render("Saving restarts the daemon so it starts polling."))

	return center(styles.Modal.Render(lipgloss.JoinVertical(lipgloss.Left, rows...)), width, height)
}

// showMRFilter offers the projects on the MR board as a filter.
func (a *App) showMRFilter() tea.Cmd {
	names, counts := a.mrs.Projects()
	if len(names) == 0 {
		return emit(toastMsg{text: "no merge requests to filter"})
	}

	items := []listItem{{Label: "all repos"}}

	for _, name := range names {
		items = append(items, listItem{
			Key:      name,
			Label:    name,
			Detail:   fmt.Sprintf("%d MR(s)", counts[name]),
			ColorIdx: a.mrs.ProjectColor(name),
			Colored:  true,
		})
	}

	a.modal = newList("Filter MRs", "type to filter by project", items, func(picked string) tea.Cmd {
		return emit(setMRFilterMsg{Project: picked})
	}).searchable()

	return nil
}
