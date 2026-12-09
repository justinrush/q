package tui

import (
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/tui/styles"
)

// noTemplate is the template field's index when no template is applied.
const noTemplate = -1

// formTemplate is the mission form's template field: which template is
// applied, and what applying it put into the form, so that switching to
// another takes back only what the template added.
type formTemplate struct {
	templates []PromptTemplate
	idx       int
	// expand fills a template's placeholders. It is nil outside an MR, where
	// there is nothing to fill them from and they are left as written.
	expand func(string) string
	// prompt is the prompt the applied template wrote, and repos the repos it
	// added, both as they were when applied.
	prompt string
	repos  []mission.Repo
}

// offersTemplate reports whether the form shows the template field: only when
// creating a mission, and only when there is a template to choose.
func (f *missionForm) offersTemplate() bool {
	return f.id == "" && f.reviewOf == "" && len(f.template.templates) > 0
}

// cycleTemplate steps the template field through none and each template.
func (f *missionForm) cycleTemplate(keyName string) {
	delta, ok := cycleDelta(keyName)
	if !ok {
		return
	}

	// Index noTemplate is the first stop, so the ring is one longer than the list.
	n := len(f.template.templates) + 1
	f.applyTemplate(((f.template.idx+1+delta)%n+n)%n - 1)
}

// showTemplatePicker lists the templates over the form.
func (f *missionForm) showTemplatePicker() modal {
	items := []listItem{{Key: "", Label: "none", Detail: "keep the prompt and repos as they are"}}

	for _, tmpl := range f.template.templates {
		detail := firstLine(tmpl.Prompt)
		if len(tmpl.Repos) > 0 {
			detail = repoCount(len(tmpl.Repos)) + " · " + detail
		}

		items = append(items, listItem{Key: tmpl.Name, Label: tmpl.Name, Detail: detail})
	}

	return newList("Template", "sets the prompt and adds the template's repos", items, func(name string) tea.Cmd {
		f.applyTemplate(f.templateIndex(name))

		return nil
	}).under(f)
}

// templateIndex finds a template by name, or noTemplate.
func (f *missionForm) templateIndex(name string) int {
	for i, tmpl := range f.template.templates {
		if tmpl.Name == name {
			return i
		}
	}

	return noTemplate
}

// applyTemplate switches the form to the template at idx, or to none.
//
// What the previous template put in is taken back first. The prompt is only
// replaced while it is empty or still exactly what the last template wrote, so
// switching templates never throws away something typed.
func (f *missionForm) applyTemplate(idx int) {
	t := &f.template
	t.idx = idx
	f.err = ""

	var next PromptTemplate
	if idx >= 0 && idx < len(t.templates) {
		next = t.templates[idx]
	}

	// A template that names an agent switches the form to it. One that does
	// not leaves the agent alone, as does going back to none.
	if next.Tool != "" && !f.launched {
		f.tool, f.model, f.effort = next.Tool, next.Model, next.Effort

		// A model the template names is kept as written, like an existing
		// mission's, even if the catalog has not listed it yet.
		if f.model == "" {
			f.resetModel()

			if next.Effort != "" {
				f.effort = next.Effort
				f.clampEffort()
			}
		}
	}

	prompt := next.Prompt
	if t.expand != nil {
		prompt = t.expand(prompt)
	}

	var notes []string

	current := f.prompt.Value()
	switch {
	case strings.TrimSpace(current) == "" || current == t.prompt:
		f.prompt.SetValue(prompt)
		t.prompt = prompt
	case prompt != "":
		notes = append(notes, "kept the prompt you typed; clear it to take the template's")
	}

	if f.reposLocked {
		f.err = strings.Join(notes, "; ")

		return
	}

	var kept []mission.Repo

	for _, repo := range parseRepoLines(f.repos.Value()) {
		if !containsRepoPath(t.repos, repo.Path) {
			kept = append(kept, repo)
		}
	}

	var inherited []mission.Repo
	if len(f.operations) > 0 {
		inherited = f.operations[f.operationIdx].Repos
	}

	merged, clashes := mergeTemplateRepos(inherited, kept, next.repos())
	t.repos = merged[len(kept):]

	lines := make([]string, 0, len(merged))
	for _, repo := range merged {
		lines = append(lines, repo.Path)
	}

	f.repos.SetValue(strings.Join(lines, "\n"))

	if len(clashes) > 0 {
		notes = append(notes, "skipped "+strings.Join(clashes, ", ")+": another repo already has that name")
	}

	f.err = strings.Join(notes, "; ")
}

// templateValue renders the template field.
func (f *missionForm) templateValue() string {
	t := f.template
	if t.idx < 0 || t.idx >= len(t.templates) {
		return styles.Disabled.Render("none") + styles.CardDetail.Render("  space to cycle, enter to choose")
	}

	value := t.templates[t.idx].Name
	if len(t.repos) > 0 {
		value += styles.CardDetail.Render("  adds " + repoCount(len(t.repos)))
	}

	return value
}

func containsRepoPath(repos []mission.Repo, path string) bool {
	for _, repo := range repos {
		if filepath.Clean(repo.Path) == filepath.Clean(path) {
			return true
		}
	}

	return false
}

func repoCount(n int) string {
	if n == 1 {
		return "1 repo"
	}

	return strconv.Itoa(n) + " repos"
}
