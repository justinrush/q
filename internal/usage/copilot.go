// Reading GitHub Copilot CLI's session event log.
//
// Copilot CLI writes an append-only JSONL event stream to
// $COPILOT_HOME/session-state/<session-id>/events.jsonl (defaulting to
// ~/.copilot). Every model call appends a `session.usage_record` carrying the
// model id, token counts, and a unique `accounting.usageId`.
//
// In Copilot's top-level usage fields, `inputTokens` is inclusive of
// `cacheReadTokens` (and `cacheWriteTokens`), whereas `copilotUsage.tokenDetails`
// reports non-overlapping counts per token type. This reader prefers
// `tokenDetails` when present and subtracts cached tokens from `inputTokens`
// otherwise, matching the convention in codex.go.

package usage

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justinrush/q/internal/mission"
)

// Copilot meters a GitHub Copilot CLI session from its events.jsonl log.
type Copilot struct {
	pricing Pricing
	homeDir string

	mu     sync.Mutex
	cached map[string]copilotCacheEntry
}

type copilotCacheEntry struct {
	size    int64
	modTime time.Time
	counts  copilotCounts
}

type copilotCounts struct {
	byRequest map[string]requestUsage
}

// NewCopilot returns a meter that prices Copilot sessions with the given table.
func NewCopilot(pricing Pricing) *Copilot {
	if pricing.Models == nil {
		pricing = DefaultPricing()
	}

	return &Copilot{pricing: pricing, cached: map[string]copilotCacheEntry{}}
}

// Tool implements [mission.Meter].
func (c *Copilot) Tool() mission.Tool { return mission.ToolCopilot }

// Meter implements [mission.Meter].
//
// It prefers ms.TranscriptPath when set, and otherwise resolves the session's
// event log under $COPILOT_HOME/session-state/<session-id>/events.jsonl.
func (c *Copilot) Meter(ms mission.Mission) (mission.Metering, bool, error) {
	path, err := c.eventsPath(ms)
	if err != nil || path == "" {
		return mission.Metering{}, false, err
	}

	counts, err := c.scan(path)
	if err != nil {
		return mission.Metering{}, false, err
	}

	if len(counts.byRequest) == 0 {
		return mission.Metering{}, false, nil
	}

	perModel := map[string]mission.ModelTokens{}
	perPhase := map[mission.Phase]map[string]mission.ModelTokens{}

	for _, r := range counts.byRequest {
		perModel[r.model] = perModel[r.model].Add(r.tokens)

		if perPhase == nil {
			continue
		}

		if r.phase == "" {
			perPhase = nil

			continue
		}

		if perPhase[r.phase] == nil {
			perPhase[r.phase] = map[string]mission.ModelTokens{}
		}

		perPhase[r.phase][r.model] = perPhase[r.phase][r.model].Add(r.tokens)
	}

	out := c.pricing.ValuePhases(perModel, perPhase)
	out.Breakdown = c.pricing.breakdown(counts.byRequest)

	return mission.Metering{Usage: out}, true, nil
}

func (c *Copilot) eventsPath(ms mission.Mission) (string, error) {
	if ms.TranscriptPath != "" {
		return ms.TranscriptPath, nil
	}

	id := ms.AgentSessionID
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id || strings.ContainsAny(id, `/\`) {
		return "", nil
	}

	home, err := c.copilotHome()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, "session-state", id, "events.jsonl"), nil
}

func (c *Copilot) copilotHome() (string, error) {
	if c.homeDir != "" {
		return c.homeDir, nil
	}

	if env := strings.TrimSpace(os.Getenv("COPILOT_HOME")); env != "" {
		return env, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating home directory: %w", err)
	}

	return filepath.Join(home, ".copilot"), nil
}

func (c *Copilot) scan(path string) (copilotCounts, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return copilotCounts{}, nil
	}

	if err != nil {
		return copilotCounts{}, fmt.Errorf("reading %s: %w", path, err)
	}

	c.mu.Lock()
	entry, ok := c.cached[path]
	c.mu.Unlock()

	if ok && entry.size == info.Size() && entry.modTime.Equal(info.ModTime()) {
		return entry.counts, nil
	}

	counts, err := parseCopilotEvents(path)
	if err != nil {
		return copilotCounts{}, err
	}

	c.mu.Lock()
	c.cached[path] = copilotCacheEntry{size: info.Size(), modTime: info.ModTime(), counts: counts}
	c.mu.Unlock()

	return counts, nil
}

type copilotParser struct {
	counts       copilotCounts
	mode         string
	effort       string
	implementing bool
	iterating    bool
}

func (p *copilotParser) apply(ev copilotEvent, lineNum int) {
	switch ev.Type {
	case "session.start", "session.model_change":
		if ev.Data.ReasoningEffort != "" {
			p.effort = ev.Data.ReasoningEffort
		}
	case "assistant.turn_start":
		if ev.Data.AgentMode != "" {
			p.mode = ev.Data.AgentMode
		}
	case "user.message":
		if p.implementing {
			p.iterating = true
		}
	case "session.usage_record":
		p.recordUsage(ev, lineNum)
	}
}

func (p *copilotParser) recordUsage(ev copilotEvent, lineNum int) {
	u := ev.Data.Usage
	if u == nil {
		return
	}

	tokens := u.tokens()
	if tokens.Zero() {
		return
	}

	phase := modePhase(p.mode)
	if phase == mission.PhaseImplement {
		p.implementing = true
	}
	if p.iterating {
		phase = mission.PhaseIterate
	}

	reqEffort := u.ReasoningEffort
	if reqEffort == "" {
		reqEffort = p.effort
	}

	id := u.usageID(ev.ID, lineNum)
	if prev, ok := p.counts.byRequest[id]; ok {
		phase = prev.phase
		reqEffort = prev.effort
	}

	p.counts.byRequest[id] = requestUsage{
		model:  u.Model,
		effort: reqEffort,
		tokens: tokens,
		phase:  phase,
	}
}

func parseCopilotEvents(path string) (copilotCounts, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return copilotCounts{}, nil
	}

	if err != nil {
		return copilotCounts{}, fmt.Errorf("opening %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	parser := copilotParser{counts: copilotCounts{byRequest: map[string]requestUsage{}}}
	lineNum := 0

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), maxLineBytes)

	for scanner.Scan() {
		lineNum++

		var ev copilotEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			continue
		}

		parser.apply(ev, lineNum)
	}

	_ = scanner.Err()

	return parser.counts, nil
}

type copilotEvent struct {
	Type string           `json:"type"`
	ID   string           `json:"id"`
	Data copilotEventData `json:"data"`
}

type copilotEventData struct {
	AgentMode       string              `json:"agentMode"`
	ReasoningEffort string              `json:"reasoningEffort"`
	Usage           *copilotUsageRecord `json:"usage"`
}

type copilotUsageRecord struct {
	Model            string `json:"model"`
	ReasoningEffort  string `json:"reasoningEffort"`
	InputTokens      int64  `json:"inputTokens"`
	OutputTokens     int64  `json:"outputTokens"`
	CacheReadTokens  int64  `json:"cacheReadTokens"`
	CacheWriteTokens int64  `json:"cacheWriteTokens"`
	Accounting       *struct {
		UsageID string `json:"usageId"`
	} `json:"accounting"`
	CopilotUsage *struct {
		TokenDetails []struct {
			TokenType  string `json:"tokenType"`
			TokenCount int64  `json:"tokenCount"`
		} `json:"tokenDetails"`
	} `json:"copilotUsage"`
}

func (u *copilotUsageRecord) usageID(eventID string, lineNum int) string {
	if u.Accounting != nil && u.Accounting.UsageID != "" {
		return u.Accounting.UsageID
	}

	if eventID != "" {
		return eventID
	}

	return "line-" + strconv.Itoa(lineNum)
}

func (u *copilotUsageRecord) tokens() mission.ModelTokens {
	if u.CopilotUsage != nil && len(u.CopilotUsage.TokenDetails) > 0 {
		var out mission.ModelTokens
		for _, detail := range u.CopilotUsage.TokenDetails {
			switch detail.TokenType {
			case "input":
				out.Input += detail.TokenCount
			case "output":
				out.Output += detail.TokenCount
			case "cache_read":
				out.CacheRead += detail.TokenCount
			case "cache_write", "cache_write_5m":
				out.CacheWrite5m += detail.TokenCount
			case "cache_write_1h":
				out.CacheWrite1h += detail.TokenCount
			}
		}

		return out
	}

	input := u.InputTokens - u.CacheReadTokens - u.CacheWriteTokens
	if input < 0 {
		input = 0
	}

	return mission.ModelTokens{
		Input:        input,
		Output:       u.OutputTokens,
		CacheRead:    u.CacheReadTokens,
		CacheWrite5m: u.CacheWriteTokens,
	}
}
