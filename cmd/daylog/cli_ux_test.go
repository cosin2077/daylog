package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"daylog/internal/journal"
)

func TestParseNaturalMinutesAndDates(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"30", 30, true},
		{"30m", 30, true},
		{"45min", 45, true},
		{"1h", 60, true},
		{"1h30m", 90, true},
		{"0", 0, false},
		{"2000", 2000, false},
		{"abc", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseNaturalMinutes(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("parseNaturalMinutes(%q) = (%d, %v), want (%d, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	anchor := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	dateCases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"today", "2026-12-01", true},
		{"yesterday", "2026-11-30", true},
		{"-1", "2026-11-30", true},
		{"-2", "2026-11-29", true},
		{"2026-11-20", "2026-11-20", true},
		{"not-a-date", "", false},
	}
	for _, tc := range dateCases {
		got, ok := parseNaturalDate(tc.in, anchor)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("parseNaturalDate(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestExpandCommandAliasAndFlagTypoHints(t *testing.T) {
	if got := expandCommandAlias([]string{"yesterday", "--json"}); !reflect.DeepEqual(got, []string{"today", "yesterday", "--json"}) {
		t.Fatalf("unexpected yesterday alias: %v", got)
	}
	if got := expandCommandAlias([]string{"week", "--no-open"}); !reflect.DeepEqual(got, []string{"report", "week", "--no-open"}) {
		t.Fatalf("unexpected week alias: %v", got)
	}
	if got := expandCommandAlias([]string{"ui", "--no-open"}); !reflect.DeepEqual(got, []string{"web", "--no-open"}) {
		t.Fatalf("unexpected ui alias: %v", got)
	}

	// Natural pause duration
	pf := flags("pause")
	mins := pf.Int("minutes", 30, "minutes")
	if err := pf.Parse([]string{"1h30m"}); err != nil || *mins != 90 {
		t.Fatalf("natural pause duration failed: mins=%d err=%v", *mins, err)
	}

	// Negative relative date on today
	tf := flags("today")
	date := tf.String("date", "", "date")
	if err := tf.Parse([]string{"-2"}); err != nil || *date != time.Now().AddDate(0, 0, -2).Format("2006-01-02") {
		t.Fatalf("natural today -2 failed: date=%q err=%v", *date, err)
	}

	// Out-of-range natural durations explain 1-1440 bounds instead of "unsupported positional".
	for _, tc := range []struct {
		cmd string
		arg string
		want string
	}{
		{"pause", "0m", "暂停时长须为 1–1440 分钟"},
		{"pause", "2000m", "暂停时长须为 1–1440 分钟"},
		{"forget", "0m", "清理时长须为 1–1440 分钟"},
		{"forget", "2000m", "清理时长须为 1–1440 分钟"},
	} {
		f := flags(tc.cmd)
		f.Int("minutes", 15, "minutes")
		err := f.Parse([]string{tc.arg})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s %s: expected %q, got %v", tc.cmd, tc.arg, tc.want, err)
		}
	}

	// Flag typo suggestion
	ef := flags("pause")
	ef.Int("minutes", 30, "minutes")
	err := ef.Parse([]string{"--minuts", "10"})
	if err == nil || !strings.Contains(err.Error(), "是否想输入 --minutes") {
		t.Fatalf("expected flag typo suggestion, got: %v", err)
	}
}

func TestWriteTodayMiniCoachAndCompletion(t *testing.T) {
	var buf bytes.Buffer
	view := journal.PeriodReport{
		EstimatedSeconds: 5400,
		Categories: []journal.CategorySummary{
			{Name: "写代码", EstimatedSeconds: 3600},
			{Name: "聊天沟通", EstimatedSeconds: 1800},
		},
		Continuity: journal.ContinuitySummary{
			LongestSeconds:  2400,
			ComparablePairs: 10,
			TaskSwitches:    4,
			FragmentSources: []journal.FragmentSource{{Name: "微信", Count: 3}},
		},
	}
	writeTodayMiniCoach(&buf, view)
	out := buf.String()
	if !strings.Contains(out, "深度产出 67%") || !strings.Contains(out, "主要干扰 微信（3次）") || !strings.Contains(out, "静音") {
		t.Fatalf("unexpected mini coach output:\n%s", out)
	}
	buf.Reset()
	view.Continuity.FragmentSources = []journal.FragmentSource{{Name: "VS Code", Count: 4}}
	writeTodayMiniCoach(&buf, view)
	if strings.Contains(buf.String(), "静音") || !strings.Contains(buf.String(), "单一主线窗口") {
		t.Fatalf("non-IM app should not get mute-message advice:\n%s", buf.String())
	}
	if err := completionCommand([]string{"invalid-shell"}); err == nil {
		t.Fatal("expected error for unsupported shell")
	}
}

func TestAdvancedHelpFits80Columns(t *testing.T) {
	for i, line := range strings.Split(advancedHelp, "\n") {
		if w := displayWidth(line); w > 80 {
			t.Fatalf("advancedHelp line %d exceeds 80 columns (%d): %q", i+1, w, line)
		}
	}
}
