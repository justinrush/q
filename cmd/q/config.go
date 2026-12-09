package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/justinrush/q/internal/azure"
	"github.com/justinrush/q/internal/k8s"
	"github.com/justinrush/q/internal/paths"
	"github.com/justinrush/q/internal/watch"
)

// cfg is the resolved configuration for this process. It is populated once by
// the root command's PersistentPreRunE, before any subcommand runs, so every
// command sees the same values and a malformed config file fails immediately
// rather than halfway through provisioning something.
var cfg = defaultSettings()

// configFlag holds the --config value, when one was given.
var configFlag string

// DefaultConfigName is the file q looks for in the user's home directory.
const DefaultConfigName = ".q-config.json"

// EnvConfig overrides the config file location entirely.
const EnvConfig = "Q_CONFIG"

// Environment variables that override individual settings. They exist because
// the daemon is started as a subprocess and a wrapper script is often the
// easiest place to point one run at a different checkout or state directory.
const (
	EnvRepoRoots     = "Q_REPO_ROOTS"
	EnvDataDir       = "Q_DATA_DIR"
	EnvStateDir      = "Q_STATE_DIR"
	EnvEditor        = "Q_EDITOR"
	EnvTerminal      = "Q_TERMINAL"
	EnvBranchPfx     = "Q_BRANCH_PREFIX"
	EnvDefaultTool   = "Q_DEFAULT_AGENT"
	EnvClaudeModel   = "Q_CLAUDE_MODEL"
	EnvCodexModel    = "Q_CODEX_MODEL"
	EnvAgyModel      = "Q_AGY_MODEL"
	EnvCopilotModel  = "Q_COPILOT_MODEL"
	EnvOpencodeModel = "Q_OPENCODE_MODEL"
	EnvLogLevel      = "Q_LOG_LEVEL"
	EnvMouse         = "Q_MOUSE"
	EnvLanes         = "Q_LANES"
	EnvMaxConcurrent = "Q_MAX_CONCURRENT"
	EnvRemoteSSH     = "Q_REMOTE_SSH"
	EnvHostName      = "Q_HOST_NAME"
)

// fileConfig is the JSON shape of ~/.q-config.json.
//
// It exists separately from settings.Settings so that the marshaling concerns —
// tags, pointers for "was this key present", tolerant shapes — stay in the cmd
// package, and the internal packages take plain Go values.
type fileConfig struct {
	Repos        *reposConfig        `json:"repos,omitempty"`
	Git          *gitConfig          `json:"git,omitempty"`
	Agents       *agentsConfig       `json:"agents,omitempty"`
	Editor       *editorConfig       `json:"editor,omitempty"`
	Terminal     *terminalConfig     `json:"terminal,omitempty"`
	Paths        *pathsConfig        `json:"paths,omitempty"`
	Cost         *costConfig         `json:"cost,omitempty"`
	TUI          *tuiConfig          `json:"tui,omitempty"`
	FeatureFlags *featureFlagsConfig `json:"featureFlags,omitempty"`
	Queue        *queueConfig        `json:"queue,omitempty"`
	Review       *reviewConfig       `json:"review,omitempty"`
	Remote       *remoteConfig       `json:"remote,omitempty"`
	GitLab       *gitlabConfig       `json:"gitlab,omitempty"`
	// Templates are the prompt templates offered when creating a mission.
	Templates []templateConfig `json:"templates,omitempty"`
	// Watches start missions from templates when the MR board changes.
	Watches []watch.Watch `json:"watches,omitempty"`
	// Tools maps a tool name to an absolute path, e.g. {"tmux": "/usr/bin/tmux"}.
	Tools    map[string]string `json:"tools,omitempty"`
	LogLevel string            `json:"logLevel,omitempty"`
}

// queueConfig configures how the daemon works through queued missions.
type reviewConfig struct {
	Tool   string `json:"tool,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// templateConfig is one prompt template: a name, a prompt, and optionally the
// repos a mission started from it adds and the agent, model and effort it runs on.
type templateConfig = watch.Template

type featureFlagsConfig struct {
	Memory         bool `json:"memory"`
	NestedMissions bool `json:"nestedMissions"`
	DebriefPanes   bool `json:"debriefPanes"`
}

type queueConfig struct {
	MaxConcurrent int `json:"maxConcurrent,omitempty"`
}

// remoteConfig pairs this q with one on another machine.
//
// Only the machine that dials is configured. Naming how to reach the other one
// is what makes this the primary of the pair; the other learns its part when
// it is first called.
type remoteConfig struct {
	// SSH is the command that gets a shell on the peer, e.g. ["ssh", "mini"].
	SSH []string `json:"ssh,omitempty"`
	// Bin is the q binary on the peer.
	Bin string `json:"bin,omitempty"`
	// Name is what this machine is called on cards. It applies whether or not q
	// is paired.
	Name string `json:"name,omitempty"`
	// Interval and TakeoverAfter are duration strings, e.g. "15s" and "5m".
	Interval      string `json:"interval,omitempty"`
	TakeoverAfter string `json:"takeoverAfter,omitempty"`
	// Witness is where the pair keeps its claim. Unlike the rest of this
	// section it is set on both machines, each with its own way of reaching
	// the same record.
	Witness *witnessConfig `json:"witness,omitempty"`
}

// witnessConfig names the pair's witness. Exactly one kind is set.
type witnessConfig struct {
	Kubernetes *kubernetesWitnessConfig `json:"kubernetes,omitempty"`
	Azure      *azureWitnessConfig      `json:"azure,omitempty"`
}

// kubernetesWitnessConfig keeps the claim in a Lease.
type kubernetesWitnessConfig struct {
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Lease      string `json:"lease,omitempty"`
}

// azureWitnessConfig keeps the claim in a blob in a storage account.
type azureWitnessConfig struct {
	Account   string `json:"account,omitempty"`
	Container string `json:"container,omitempty"`
	Blob      string `json:"blob,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
}

type tuiConfig struct {
	Mouse *bool   `json:"mouse,omitempty"`
	Lanes *string `json:"lanes,omitempty"`
}

type reposConfig struct {
	Roots    []string `json:"roots,omitempty"`
	MaxDepth int      `json:"maxDepth,omitempty"`
	Skip     []string `json:"skip,omitempty"`
}

type gitConfig struct {
	BranchPrefix string `json:"branchPrefix,omitempty"`
}

type agentsConfig struct {
	Default  string       `json:"default,omitempty"`
	Agy      *agentConfig `json:"agy,omitempty"`
	Copilot  *agentConfig `json:"copilot,omitempty"`
	Claude   *agentConfig `json:"claude,omitempty"`
	Codex    *codexConfig `json:"codex,omitempty"`
	Opencode *agentConfig `json:"opencode,omitempty"`
	// ModelRefresh is a duration string, e.g. "6h", bounding how stale the model
	// list on the board may be.
	ModelRefresh string `json:"modelRefresh,omitempty"`
}

type agentConfig struct {
	Bin    string   `json:"bin,omitempty"`
	Args   []string `json:"args,omitempty"`
	Model  string   `json:"model,omitempty"`
	Effort string   `json:"effort,omitempty"`
	Models []string `json:"models,omitempty"`
}

type codexConfig struct {
	Bin       string   `json:"bin,omitempty"`
	Args      []string `json:"args,omitempty"`
	Model     string   `json:"model,omitempty"`
	Effort    string   `json:"effort,omitempty"`
	Models    []string `json:"models,omitempty"`
	ConfigDir string   `json:"configDir,omitempty"`
	Profile   string   `json:"profile,omitempty"`
}

type editorConfig struct {
	Command []string `json:"command,omitempty"`
}

type terminalConfig struct {
	Mode    string   `json:"mode,omitempty"`
	Command []string `json:"command,omitempty"`
}

type pathsConfig struct {
	Data  string `json:"dataDir,omitempty"`
	State string `json:"stateDir,omitempty"`
}

// costConfig configures the running total on a mission card.
//
// Prices are in dollars per million tokens, matching how they are published, so
// a rate can be copied from the pricing page without arithmetic:
//
//	"cost": {"models": {"claude-opus-5": {"input": 5, "output": 25}}}
type costConfig struct {
	Disabled bool                   `json:"disabled,omitempty"`
	Models   map[string]priceConfig `json:"models,omitempty"`
}

type priceConfig struct {
	Input     float64 `json:"input"`
	Output    float64 `json:"output"`
	CacheRead float64 `json:"cacheRead,omitempty"`
}

// loadConfig resolves the effective settings: built-in defaults, then the config
// file, then environment overrides.
//
// A missing config file is not an error — q is expected to work with no
// configuration at all — but a malformed one is, because silently falling back
// to defaults would hide the typo that caused it.
func loadConfig(path string) (settings, error) {
	out := defaultSettings()

	file, err := readConfigFile(path)
	if err != nil {
		return out, err
	}

	applyFile(&out, file)
	applyEnv(&out)
	expandSettings(&out)

	return out, nil
}

// readConfigFile reads and decodes the config file, returning the zero value
// when there is none to read.
func readConfigFile(path string) (fileConfig, error) {
	var file fileConfig

	if path == "" {
		return file, nil
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return file, nil
	}

	if err != nil {
		return file, fmt.Errorf("reading %s: %w", path, err)
	}

	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&file); err != nil {
		return file, fmt.Errorf("parsing %s: %w", path, err)
	}

	return file, nil
}

// configPath returns the config file q should read, or "" when there is none.
//
// The search order is the --config flag, then $Q_CONFIG, then ~/.q-config.json,
// then the XDG location. The first path that exists wins; when none does, the
// home-directory path is returned anyway so `q config path` can say where to
// create one.
func configPath() string {
	if configFlag != "" {
		return expandHome(configFlag)
	}

	if env := strings.TrimSpace(os.Getenv(EnvConfig)); env != "" {
		return expandHome(env)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}

	primary := filepath.Join(home, DefaultConfigName)
	if _, err := os.Stat(primary); err == nil {
		return primary
	}

	if dirs, err := paths.Resolve(paths.Overrides{}); err == nil {
		if _, err := os.Stat(dirs.ConfigFile()); err == nil {
			return dirs.ConfigFile()
		}
	}

	return primary
}

// applyFile layers the config file over the defaults. Only keys the file
// actually set are applied, which is why the sections are pointers.
func applyFile(out *settings, file fileConfig) {
	if r := file.Repos; r != nil {
		if len(r.Roots) > 0 {
			out.Repos.Roots = r.Roots
		}

		if r.MaxDepth > 0 {
			out.Repos.MaxDepth = r.MaxDepth
		}

		if len(r.Skip) > 0 {
			out.Repos.Skip = r.Skip
		}
	}

	if g := file.Git; g != nil && g.BranchPrefix != "" {
		out.Git.BranchPrefix = g.BranchPrefix
	}

	applyAgents(out, file.Agents)

	if e := file.Editor; e != nil && len(e.Command) > 0 {
		out.Editor.Command = e.Command
	}

	if t := file.Terminal; t != nil {
		if t.Mode != "" {
			out.Terminal.Mode = t.Mode
		}

		if len(t.Command) > 0 {
			out.Terminal.Command = t.Command
		}
	}

	if p := file.Paths; p != nil {
		out.Paths.Data = firstNonEmpty(p.Data, out.Paths.Data)
		out.Paths.State = firstNonEmpty(p.State, out.Paths.State)
	}

	if c := file.Cost; c != nil {
		out.Cost.Disabled = c.Disabled

		for model, price := range c.Models {
			if out.Cost.Models == nil {
				out.Cost.Models = map[string]modelPriceSettings{}
			}

			out.Cost.Models[model] = modelPriceSettings{
				Input:     price.Input,
				Output:    price.Output,
				CacheRead: price.CacheRead,
			}
		}
	}

	if t := file.TUI; t != nil && t.Mouse != nil {
		out.TUI.Mouse = *t.Mouse
	}

	if t := file.TUI; t != nil && t.Lanes != nil {
		out.TUI.Lanes = strings.TrimSpace(*t.Lanes)
	}

	if file.FeatureFlags != nil {
		out.Features.Memory = file.FeatureFlags.Memory
		out.Features.NestedMissions = file.FeatureFlags.NestedMissions
		out.Features.DebriefPanes = file.FeatureFlags.DebriefPanes
	}
	if q := file.Queue; q != nil && q.MaxConcurrent > 0 {
		out.Queue.MaxConcurrent = q.MaxConcurrent
	}

	if r := file.Review; r != nil {
		out.Review = reviewSettings{Tool: r.Tool, Model: r.Model, Effort: r.Effort}
	}

	applyRemote(out, file.Remote)
	applyGitLab(out, file.GitLab)

	if file.Templates != nil {
		out.Templates = file.Templates
	}

	if file.Watches != nil {
		out.Watches = file.Watches
	}

	for name, path := range file.Tools {
		out.Tools[name] = path
	}

	if file.LogLevel != "" {
		out.LogLevel = file.LogLevel
	}
}

// applyRemote layers the remote section.
func applyRemote(out *settings, r *remoteConfig) {
	if r == nil {
		return
	}

	if len(r.SSH) > 0 {
		out.Remote.SSH = r.SSH
	}

	out.Remote.Bin = firstNonEmpty(r.Bin, out.Remote.Bin)
	out.Remote.Name = firstNonEmpty(r.Name, out.Remote.Name)

	if d, ok := parseRefresh(r.Interval); ok {
		out.Remote.Interval = d
	}

	if d, ok := parseRefresh(r.TakeoverAfter); ok {
		out.Remote.TakeoverAfter = d
	}

	if w := r.Witness; w != nil {
		if k := w.Kubernetes; k != nil {
			out.Remote.Witness.Kubernetes = &k8s.Config{
				Kubeconfig: k.Kubeconfig, Context: k.Context, Namespace: k.Namespace, Name: k.Lease,
			}
		}

		if a := w.Azure; a != nil {
			out.Remote.Witness.Azure = &azure.Config{
				Account: a.Account, Container: a.Container, Blob: a.Blob, Endpoint: a.Endpoint,
			}
		}
	}
}

// applyAgents layers the agents section.
func applyAgents(out *settings, agents *agentsConfig) {
	if agents == nil {
		return
	}

	if agents.Default != "" {
		out.Agents.Default = agents.Default
	}

	if d, ok := parseRefresh(agents.ModelRefresh); ok {
		out.Agents.ModelRefresh = d
	}

	if c := agents.Agy; c != nil {
		out.Agents.Agy.Bin = firstNonEmpty(c.Bin, out.Agents.Agy.Bin)
		applyAgentModels(&out.Agents.Agy, c.Model, c.Effort, c.Models)
		if c.Args != nil {
			out.Agents.Agy.Args = c.Args
		}
	}

	if c := agents.Copilot; c != nil {
		out.Agents.Copilot.Bin = firstNonEmpty(c.Bin, out.Agents.Copilot.Bin)
		applyAgentModels(&out.Agents.Copilot, c.Model, c.Effort, c.Models)
		if c.Args != nil {
			out.Agents.Copilot.Args = c.Args
		}
	}

	if c := agents.Claude; c != nil {
		out.Agents.Claude.Bin = firstNonEmpty(c.Bin, out.Agents.Claude.Bin)
		applyAgentModels(&out.Agents.Claude, c.Model, c.Effort, c.Models)

		if len(c.Args) > 0 {
			out.Agents.Claude.Args = c.Args
		}
	}

	if c := agents.Codex; c != nil {
		out.Agents.Codex.Bin = firstNonEmpty(c.Bin, out.Agents.Codex.Bin)
		out.Agents.Codex.ConfigDir = firstNonEmpty(c.ConfigDir, out.Agents.Codex.ConfigDir)
		out.Agents.Codex.Profile = firstNonEmpty(c.Profile, out.Agents.Codex.Profile)
		applyAgentModels(&out.Agents.Codex.agentSettings, c.Model, c.Effort, c.Models)

		if len(c.Args) > 0 {
			out.Agents.Codex.Args = c.Args
		}
	}

	if c := agents.Opencode; c != nil {
		out.Agents.Opencode.Bin = firstNonEmpty(c.Bin, out.Agents.Opencode.Bin)
		applyAgentModels(&out.Agents.Opencode, c.Model, c.Effort, c.Models)
		if c.Args != nil {
			out.Agents.Opencode.Args = c.Args
		}
	}
}

// applyAgentModels layers the model keys shared by every agent.
func applyAgentModels(out *agentSettings, model, effort string, models []string) {
	out.Model = firstNonEmpty(model, out.Model)
	out.Effort = firstNonEmpty(effort, out.Effort)

	if len(models) > 0 {
		out.Models = models
	}
}

// parseRefresh reads a refresh interval, ignoring one that is unparseable or not
// positive. A bad value leaves the daemon's own default in place rather than
// disabling refreshes, which would silently freeze the board's model list.
func parseRefresh(v string) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}

	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, false
	}

	return d, true
}

// applyEnv layers environment variables over the file.
func applyEnv(out *settings) {
	if v := strings.TrimSpace(os.Getenv(EnvRepoRoots)); v != "" {
		out.Repos.Roots = splitList(v)
	}

	if v := strings.TrimSpace(os.Getenv(EnvDataDir)); v != "" {
		out.Paths.Data = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvStateDir)); v != "" {
		out.Paths.State = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvEditor)); v != "" {
		out.Editor.Command = strings.Fields(v)
	}

	if v := strings.TrimSpace(os.Getenv(EnvTerminal)); v != "" {
		out.Terminal.Mode = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvBranchPfx)); v != "" {
		out.Git.BranchPrefix = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvDefaultTool)); v != "" {
		out.Agents.Default = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvClaudeModel)); v != "" {
		out.Agents.Claude.Model = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvAgyModel)); v != "" {
		out.Agents.Agy.Model = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvCopilotModel)); v != "" {
		out.Agents.Copilot.Model = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvCodexModel)); v != "" {
		out.Agents.Codex.Model = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvOpencodeModel)); v != "" {
		out.Agents.Opencode.Model = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvLogLevel)); v != "" {
		out.LogLevel = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvMouse)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			out.TUI.Mouse = b
		}
	}

	if v := strings.TrimSpace(os.Getenv(EnvLanes)); v != "" {
		out.TUI.Lanes = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvRemoteSSH)); v != "" {
		out.Remote.SSH = strings.Fields(v)
	}

	if v := strings.TrimSpace(os.Getenv(EnvHostName)); v != "" {
		out.Remote.Name = v
	}

	if v := strings.TrimSpace(os.Getenv(EnvMaxConcurrent)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			out.Queue.MaxConcurrent = n
		}
	}
}

// expandSettings resolves ~ in every path-shaped value, so the rest of q never
// has to wonder whether a path has been expanded yet.
func expandSettings(out *settings) {
	for i, root := range out.Repos.Roots {
		out.Repos.Roots[i] = expandHome(root)
	}

	out.Paths.Data = expandHome(out.Paths.Data)
	out.Paths.State = expandHome(out.Paths.State)
	out.Agents.Agy.Bin = expandHome(out.Agents.Agy.Bin)
	out.Agents.Copilot.Bin = expandHome(out.Agents.Copilot.Bin)
	out.Agents.Claude.Bin = expandHome(out.Agents.Claude.Bin)
	out.Agents.Codex.Bin = expandHome(out.Agents.Codex.Bin)
	out.Agents.Codex.ConfigDir = expandHome(out.Agents.Codex.ConfigDir)
	out.Agents.Opencode.Bin = expandHome(out.Agents.Opencode.Bin)

	for name, path := range out.Tools {
		out.Tools[name] = expandHome(path)
	}
}

// expandHome resolves a leading ~ against the user's home directory.
func expandHome(p string) string {
	if p == "" || !strings.HasPrefix(p, "~") {
		return p
	}

	rest, _ := strings.CutPrefix(p, "~")
	if rest != "" && !strings.HasPrefix(rest, "/") {
		return p
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}

	return filepath.Join(home, rest)
}

// splitList splits an OS-path-list-separated value, e.g. Q_REPO_ROOTS.
func splitList(v string) []string {
	var out []string

	for _, entry := range strings.Split(v, string(os.PathListSeparator)) {
		if entry = strings.TrimSpace(entry); entry != "" {
			out = append(out, entry)
		}
	}

	return out
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}

	return ""
}

// pathOverrides converts the configured directories into the form paths takes.
func pathOverrides() paths.Overrides {
	return paths.Overrides{Data: cfg.Paths.Data, State: cfg.Paths.State}
}

// writeSampleConfig writes a fully populated config file to w, so `q config init`
// produces something a user can edit rather than an empty object.
//
// Every key is written with its current effective value, which makes the file
// double as documentation of what q resolved on this machine.
func writeSampleConfig(w io.Writer, s settings) error {
	file := fileConfig{
		Repos: &reposConfig{Roots: s.Repos.Roots, MaxDepth: s.Repos.MaxDepth, Skip: s.Repos.Skip},
		Git:   &gitConfig{BranchPrefix: branchPrefixOrUser(s)},
		Agents: &agentsConfig{
			Default: s.Agents.Default,
			Agy:     &agentConfig{Bin: s.Agents.Agy.Bin, Args: s.Agents.Agy.Args, Model: s.Agents.Agy.Model, Effort: s.Agents.Agy.Effort, Models: s.Agents.Agy.Models},
			Copilot: &agentConfig{Bin: s.Agents.Copilot.Bin, Args: s.Agents.Copilot.Args, Model: s.Agents.Copilot.Model, Effort: s.Agents.Copilot.Effort, Models: s.Agents.Copilot.Models},
			Claude: &agentConfig{
				Bin:    s.Agents.Claude.Bin,
				Args:   s.Agents.Claude.Args,
				Model:  s.Agents.Claude.Model,
				Effort: s.Agents.Claude.Effort,
				Models: s.Agents.Claude.Models,
			},
			Codex: &codexConfig{
				Bin:       s.Agents.Codex.Bin,
				Args:      s.Agents.Codex.Args,
				Model:     s.Agents.Codex.Model,
				Effort:    s.Agents.Codex.Effort,
				Models:    s.Agents.Codex.Models,
				ConfigDir: s.Agents.Codex.ConfigDir,
				Profile:   s.Agents.Codex.Profile,
			},
			Opencode: &agentConfig{
				Bin:    s.Agents.Opencode.Bin,
				Args:   s.Agents.Opencode.Args,
				Model:  s.Agents.Opencode.Model,
				Effort: s.Agents.Opencode.Effort,
				Models: s.Agents.Opencode.Models,
			},
			ModelRefresh: refreshString(s.Agents.ModelRefresh),
		},
		Editor:   &editorConfig{Command: s.Editor.Command},
		Terminal: &terminalConfig{Mode: s.Terminal.Mode, Command: s.Terminal.Command},
		Paths:    &pathsConfig{Data: s.Paths.Data, State: s.Paths.State},
		TUI:      &tuiConfig{Mouse: &s.TUI.Mouse, Lanes: &s.TUI.Lanes},
		Queue:    &queueConfig{MaxConcurrent: s.Queue.MaxConcurrent},
		FeatureFlags: &featureFlagsConfig{
			Memory:         s.Features.Memory,
			NestedMissions: s.Features.NestedMissions,
			DebriefPanes:   s.Features.DebriefPanes,
		},
		Review: &reviewConfig{Tool: s.Review.Tool, Model: s.Review.Model, Effort: s.Review.Effort},
		Remote: &remoteConfig{
			SSH:           s.Remote.SSH,
			Bin:           s.Remote.Bin,
			Name:          s.Remote.Name,
			Interval:      refreshString(s.Remote.Interval),
			TakeoverAfter: refreshString(s.Remote.TakeoverAfter),
			Witness:       witnessFile(s.Remote.Witness),
		},
		GitLab:   gitlabFile(s.GitLab.Instances),
		Tools:    s.Tools,
		LogLevel: s.LogLevel,
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")

	return enc.Encode(file)
}

// witnessFile renders the witness settings as the config file writes them, nil
// when there is no witness.
func witnessFile(w witnessSettings) *witnessConfig {
	if w.Kubernetes == nil && w.Azure == nil {
		return nil
	}

	out := &witnessConfig{}

	if k := w.Kubernetes; k != nil {
		out.Kubernetes = &kubernetesWitnessConfig{
			Kubeconfig: k.Kubeconfig, Context: k.Context, Namespace: k.Namespace, Lease: k.Name,
		}
	}

	if a := w.Azure; a != nil {
		out.Azure = &azureWitnessConfig{
			Account: a.Account, Container: a.Container, Blob: a.Blob, Endpoint: a.Endpoint,
		}
	}

	return out
}

// branchPrefixOrUser resolves the branch prefix the way the launcher will, so a
// generated config shows the real value rather than an empty string.
func branchPrefixOrUser(s settings) string {
	if s.Git.BranchPrefix != "" {
		return s.Git.BranchPrefix
	}

	for _, key := range []string{"USER", "LOGNAME"} {
		if v := os.Getenv(key); v != "" {
			return v
		}
	}

	return "q"
}

// createConfigFile writes the effective settings to path.
//
// It refuses to clobber an existing file without --force, because the file it
// would replace is hand-edited by definition.
func createConfigFile(path string, force bool) (string, error) {
	if path == "" {
		return "", errors.New("no config path could be resolved; set Q_CONFIG or pass --config")
	}

	if _, err := os.Stat(path); err == nil && !force {
		return "", fmt.Errorf("%s already exists (pass --force to overwrite)", path)
	}

	if err := os.MkdirAll(filepath.Dir(path), paths.DirMode); err != nil {
		return "", fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}

	var buf strings.Builder
	if err := writeSampleConfig(&buf, cfg); err != nil {
		return "", err
	}

	if err := os.WriteFile(path, []byte(buf.String()), paths.FileMode); err != nil {
		return "", fmt.Errorf("writing %s: %w", path, err)
	}

	return path, nil
}

// refreshString renders a refresh interval for the sample config, leaving it out
// when the daemon's own default applies.
func refreshString(d time.Duration) string {
	if d <= 0 {
		return ""
	}

	return d.String()
}
