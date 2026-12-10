package usage

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/justinrush/q/internal/mission"
)

func TestCopilotMeterReadsSessionStateEvents(t *testing.T) {
	home := t.TempDir()
	sessionID := "17f5e848-5f94-480a-9bfc-7a743762fe6a"
	dir := filepath.Join(home, "session-state", sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	events := "" +
		`{"type":"session.start","id":"e0","data":{"selectedModel":"gemini-4-hydrogen","reasoningEffort":"medium"}}` + "\n" +
		`{"type":"assistant.turn_start","id":"e1","data":{"turnId":"0","agentMode":"plan"}}` + "\n" +
		// Uses copilotUsage.tokenDetails (non-overlapping input/cache_read/output).
		`{"type":"session.usage_record","id":"e2","data":{"usage":{"accounting":{"usageId":"u1"},"model":"gemini-4-hydrogen","reasoningEffort":"medium","inputTokens":28730,"outputTokens":140,"cacheReadTokens":24125,"cacheWriteTokens":0,"copilotUsage":{"tokenDetails":[{"tokenType":"input","tokenCount":4605},{"tokenType":"cache_read","tokenCount":24125},{"tokenType":"cache_write","tokenCount":0},{"tokenType":"output","tokenCount":140}]}}}}` + "\n" +
		// Duplicate usageId should be deduplicated rather than double-counted.
		`{"type":"session.usage_record","id":"e2-dup","data":{"usage":{"accounting":{"usageId":"u1"},"model":"gemini-4-hydrogen","reasoningEffort":"medium","inputTokens":28730,"outputTokens":140,"cacheReadTokens":24125,"cacheWriteTokens":0,"copilotUsage":{"tokenDetails":[{"tokenType":"input","tokenCount":4605},{"tokenType":"cache_read","tokenCount":24125},{"tokenType":"cache_write","tokenCount":0},{"tokenType":"output","tokenCount":140}]}}}}` + "\n" +
		`{"type":"assistant.turn_start","id":"e3","data":{"turnId":"1","agentMode":"interactive"}}` + "\n" +
		// Fallback path without tokenDetails: inputTokens is inclusive of cacheReadTokens.
		`{"type":"session.usage_record","id":"e4","data":{"usage":{"accounting":{"usageId":"u2"},"model":"gemini-4-neon","inputTokens":10000,"outputTokens":500,"cacheReadTokens":4000,"cacheWriteTokens":0}}}` + "\n" +
		`{"type":"user.message","id":"e5","data":{"content":"follow up"}}` + "\n" +
		`{"type":"session.usage_record","id":"e6","data":{"usage":{"accounting":{"usageId":"u3"},"model":"claude-opus-5.5","reasoningEffort":"high","inputTokens":2000,"outputTokens":100,"cacheReadTokens":1000,"cacheWriteTokens":0}}}` + "\n" +
		// Half-written trailing line should be skipped.
		`{"type":"session.usage_record","data":{"usage":`

	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, []byte(events), 0o600); err != nil {
		t.Fatal(err)
	}

	meter := NewCopilot(DefaultPricing())
	meter.homeDir = home

	metering, measured, err := meter.Meter(mission.Mission{
		Tool:           mission.ToolCopilot,
		AgentSessionID: sessionID,
	})
	if err != nil {
		t.Fatalf("Meter() error = %v", err)
	}
	if !measured {
		t.Fatal("Meter() measured = false, want true")
	}
	if metering.Usage.Unpriced {
		t.Fatalf("Usage.Unpriced = true, want false; perModel = %+v", metering.Usage.PerModel)
	}

	// gemini-4-hydrogen: 4605*1.5 + 24125*0.075 + 140*7.5 = 9766.875 / 1e6 = 0.009766875
	// gemini-4-neon: 6000*3 + 4000*0.15 + 500*15 = 26100 / 1e6 = 0.0261
	// claude-opus-5.5: 1000*4 + 1000*0.2 + 100*20 = 6200 / 1e6 = 0.0062
	wantUSD := 0.009766875 + 0.0261 + 0.0062
	if math.Abs(metering.Usage.USD-wantUSD) > 1e-9 {
		t.Fatalf("Usage.USD = %.9f, want %.9f", metering.Usage.USD, wantUSD)
	}

	if got := metering.Usage.PerModel["gemini-4-neon"]; got != (mission.ModelTokens{Input: 6000, Output: 500, CacheRead: 4000}) {
		t.Fatalf("gemini-4-neon tokens = %+v", got)
	}

	if len(metering.Usage.Phases) != 3 {
		t.Fatalf("Phases = %+v, want plan/implement/iterate", metering.Usage.Phases)
	}
	if math.Abs(metering.Usage.Phases[mission.PhasePlan].USD-0.009766875) > 1e-9 {
		t.Fatalf("plan USD = %.9f", metering.Usage.Phases[mission.PhasePlan].USD)
	}
	if math.Abs(metering.Usage.Phases[mission.PhaseImplement].USD-0.0261) > 1e-9 {
		t.Fatalf("implement USD = %.9f", metering.Usage.Phases[mission.PhaseImplement].USD)
	}
	if math.Abs(metering.Usage.Phases[mission.PhaseIterate].USD-0.0062) > 1e-9 {
		t.Fatalf("iterate USD = %.9f", metering.Usage.Phases[mission.PhaseIterate].USD)
	}
}

func TestCopilotMeterMissingOrEmptySession(t *testing.T) {
	meter := NewCopilot(DefaultPricing())
	meter.homeDir = t.TempDir()

	for _, ms := range []mission.Mission{
		{Tool: mission.ToolCopilot},
		{Tool: mission.ToolCopilot, AgentSessionID: "does-not-exist"},
		{Tool: mission.ToolCopilot, AgentSessionID: "../escape"},
	} {
		_, measured, err := meter.Meter(ms)
		if err != nil || measured {
			t.Errorf("Meter(%q) = measured:%v err:%v, want false, nil", ms.AgentSessionID, measured, err)
		}
	}
}

func TestCopilotMeterPrefersTranscriptPathAndRefreshesCache(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	line1 := `{"type":"session.usage_record","id":"e1","data":{"usage":{"accounting":{"usageId":"u1"},"model":"gemini-3.8-flash","inputTokens":1000000,"outputTokens":0,"cacheReadTokens":0}}}` + "\n"
	if err := os.WriteFile(path, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}

	meter := NewCopilot(DefaultPricing())
	ms := mission.Mission{Tool: mission.ToolCopilot, TranscriptPath: path}

	first, ok, err := meter.Meter(ms)
	if err != nil || !ok || math.Abs(first.Usage.USD-0.75) > 1e-9 {
		t.Fatalf("first Meter() = %+v, %v, %v", first, ok, err)
	}

	line2 := `{"type":"session.usage_record","id":"e2","data":{"usage":{"accounting":{"usageId":"u2"},"model":"gemini-3.8-flash","inputTokens":1000000,"outputTokens":0,"cacheReadTokens":0}}}` + "\n"
	if err := os.WriteFile(path, []byte(line1+line2), 0o600); err != nil {
		t.Fatal(err)
	}

	second, ok, err := meter.Meter(ms)
	if err != nil || !ok || math.Abs(second.Usage.USD-1.5) > 1e-9 {
		t.Fatalf("second Meter() = %+v, %v, %v", second, ok, err)
	}
}
