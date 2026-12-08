package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/justinrush/q/internal/notify"
)

func TestNotifyFlagsBuildEachAction(t *testing.T) {
	t.Setenv("Q_MISSION_ID", "ms_env")

	in, err := notifyFlags{title: "t", text: "hi"}.input(nil)
	if err != nil || in.Action.Kind != notify.ActionText || in.Action.Text != "hi" || in.Source != "ms_env" {
		t.Fatalf("text: %+v %v", in, err)
	}
	in, err = notifyFlags{title: "t", url: "https://example.com", source: "ms_flag"}.input(nil)
	if err != nil || in.Action.Kind != notify.ActionWeb || in.Source != "ms_flag" {
		t.Fatalf("web: %+v %v", in, err)
	}
	in, err = notifyFlags{title: "t", mission: "ms_1"}.input(nil)
	if err != nil || in.Action.Kind != notify.ActionMission || in.Action.MissionID != "ms_1" {
		t.Fatalf("mission: %+v %v", in, err)
	}
}

func TestNotifyFlagsReadTextFromStdin(t *testing.T) {
	in, err := notifyFlags{title: "t", text: "-"}.input(strings.NewReader("line one\nline two\n"))
	if err != nil || in.Action.Text != "line one\nline two" {
		t.Fatalf("%q %v", in.Action.Text, err)
	}
}

func TestNotifyFlagsRejectBadCombinations(t *testing.T) {
	for name, f := range map[string]notifyFlags{
		"no action":  {title: "t"},
		"two":        {title: "t", text: "x", url: "https://a.b"},
		"no title":   {text: "x"},
		"bad scheme": {title: "t", url: "file:///etc/hosts"},
	} {
		if _, err := f.input(nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Cobra's own checks run before the daemon is contacted, so these fail fast.
func TestNotifyAddRequiresOneAction(t *testing.T) {
	for _, args := range [][]string{
		{"add", "--title", "t"},
		{"add", "--title", "t", "--text", "x", "--url", "https://a.b"},
		{"add", "--text", "x"},
		{"ack"},
	} {
		cmd := buildNotifySubcommand()
		cmd.SetArgs(args)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		if err := cmd.Execute(); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
}

func TestPrintNotificationsNewestFirstTable(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var b bytes.Buffer
	err := printNotifications(&b, []notify.Notification{
		{ID: "ntf_a", CreatedAt: now.Add(-5 * time.Minute), Input: notify.Input{Title: "MR ready", Action: notify.Action{Kind: notify.ActionWeb}}},
	}, false, now)
	if err != nil || !strings.Contains(b.String(), "ntf_a") || !strings.Contains(b.String(), "5m") || !strings.Contains(b.String(), "MR ready") {
		t.Fatalf("%s %v", b.String(), err)
	}
	b.Reset()
	if err := printNotifications(&b, nil, true, now); err != nil || strings.TrimSpace(b.String()) != "[]" {
		t.Fatalf("empty json: %q", b.String())
	}
}
