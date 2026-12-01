package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/justinrush/q/internal/daemon"
	"github.com/justinrush/q/internal/gitlab"
	"github.com/justinrush/q/internal/runner"
	"github.com/justinrush/q/internal/tui"
	"github.com/spf13/cobra"
)

// gitlabConfig lists the GitLab instances the MR board polls:
//
//	"gitlab": {"instances": [{"name": "work", "url": "https://gitlab.example.com", "refresh": "5m"}]}
type gitlabConfig struct {
	Instances []gitlabInstanceConfig `json:"instances,omitempty"`
}

type gitlabInstanceConfig struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Refresh is a duration string; 5m when absent.
	Refresh string `json:"refresh,omitempty"`
	// TokenEnv names an environment variable holding a token. Without it,
	// glab's stored token for the host is used.
	TokenEnv string `json:"tokenEnv,omitempty"`
}

// gitlabSettings is the resolved gitlab section.
type gitlabSettings struct {
	Instances []gitlab.Instance
}

// applyGitLab layers the gitlab section.
func applyGitLab(out *settings, g *gitlabConfig) {
	if g == nil {
		return
	}

	out.GitLab.Instances = nil

	for _, c := range g.Instances {
		inst := gitlab.Instance{
			Name:     strings.TrimSpace(c.Name),
			URL:      strings.TrimSpace(c.URL),
			TokenEnv: strings.TrimSpace(c.TokenEnv),
			Refresh:  gitlab.DefaultRefresh,
		}

		if d, ok := parseRefresh(c.Refresh); ok {
			inst.Refresh = d
		}

		if inst.Name == "" || inst.URL == "" {
			continue
		}

		out.GitLab.Instances = append(out.GitLab.Instances, inst)
	}
}

// gitlabFile renders the instances as the config file writes them.
func gitlabFile(instances []gitlab.Instance) *gitlabConfig {
	if len(instances) == 0 {
		return nil
	}

	out := &gitlabConfig{}

	for _, inst := range instances {
		out.Instances = append(out.Instances, gitlabInstanceConfig{
			Name:     inst.Name,
			URL:      inst.URL,
			Refresh:  refreshString(inst.Interval()),
			TokenEnv: inst.TokenEnv,
		})
	}

	return out
}

// validateGitLabInstance checks an instance before it is saved.
func validateGitLabInstance(inst gitlab.Instance) error {
	if strings.TrimSpace(inst.Name) == "" {
		return errors.New("a GitLab instance needs a name")
	}

	u, err := url.Parse(inst.BaseURL())
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not a GitLab URL", inst.URL)
	}

	return nil
}

// upsertGitLabInstance replaces the instance with the same name, or appends it.
func upsertGitLabInstance(instances []gitlab.Instance, inst gitlab.Instance) []gitlab.Instance {
	out := make([]gitlab.Instance, 0, len(instances)+1)
	replaced := false

	for _, existing := range instances {
		if existing.Name == inst.Name {
			out = append(out, inst)
			replaced = true

			continue
		}

		out = append(out, existing)
	}

	if !replaced {
		out = append(out, inst)
	}

	return out
}

// saveGitLabInstance adds or replaces an instance in the config file and
// restarts the daemon so it starts polling it.
func saveGitLabInstance(ctx context.Context, in tui.GitLabInstance) error {
	inst := gitlab.Instance{
		Name:     strings.TrimSpace(in.Name),
		URL:      strings.TrimRight(strings.TrimSpace(in.URL), "/"),
		Refresh:  in.Refresh,
		TokenEnv: strings.TrimSpace(in.TokenEnv),
	}

	if inst.Refresh <= 0 {
		inst.Refresh = gitlab.DefaultRefresh
	}

	if err := validateGitLabInstance(inst); err != nil {
		return err
	}

	path := configPath()
	if path == "" {
		return errors.New("no configuration path is available")
	}

	// Re-read the file rather than trusting cfg, so an instance added by hand
	// since the board opened is not dropped.
	file, err := readConfigFile(path)
	if err != nil {
		return err
	}

	var current settings
	applyGitLab(&current, file.GitLab)

	instances := upsertGitLabInstance(current.GitLab.Instances, inst)

	if err := writeConfigKey(path, "gitlab", gitlabFile(instances)); err != nil {
		return err
	}

	cfg.GitLab.Instances = instances

	command := &cobra.Command{}
	command.SetContext(ctx)

	if err := restartDaemon(command); err != nil {
		return fmt.Errorf("instance was saved, but daemon restart failed: %w", err)
	}

	return nil
}

// gitlabSources builds a client for every configured instance.
//
// glab is optional: without it, only instances with a tokenEnv can poll, and
// the others report why on the board.
func gitlabSources(s settings, run runner.Runner, logger *slog.Logger) []daemon.GitLabSource {
	if len(s.GitLab.Instances) == 0 {
		return nil
	}

	glab, err := resolveTool(s, toolGlab)
	if err != nil {
		logger.Info("glab is unavailable; GitLab instances need a tokenEnv", "error", err)

		glab = ""
	}

	tokens := gitlab.GlabTokens(run, glab)

	out := make([]daemon.GitLabSource, 0, len(s.GitLab.Instances))
	for _, inst := range s.GitLab.Instances {
		out = append(out, gitlab.NewClient(inst, tokens, nil))
	}

	return out
}

// writeConfigKey replaces one top-level key of the config file, keeping every
// other key exactly as written.
func writeConfigKey(path, key string, value any) error {
	return editConfigRoot(path, func(root map[string]json.RawMessage) error {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}

		root[key] = encoded

		return nil
	})
}
