package vocab

import (
	"os"
	"path/filepath"
	"testing"

	"warehouse-audio/internal/infer"
)

func TestApplyLongestFirstAndNoCascade(t *testing.T) {
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	rules := []Rule{
		{From: "人工智能", To: "AI"},
		{From: "人工", To: "人"}, // shorter rule must not win on overlap
		{From: "嗯", To: ""},
	}
	if err := s.Replace(rules); err != nil {
		t.Fatal(err)
	}
	// NewReplacer is a single pass: "人工智能" wins over "人工" at the same
	// position, and the result is not re-scanned (no cascading replacements).
	got := s.Apply("人工智能时代，嗯，人工。")
	want := "AI时代，，人。"
	if got != want {
		t.Fatalf("apply = %q, want %q", got, want)
	}
}

func TestApplyKeepsTextWhenNoRules(t *testing.T) {
	s, _ := New("")
	in := "原文不改动"
	if got := s.Apply(in); got != in {
		t.Fatalf("no-op changed text: %q", got)
	}
	var nilStore *Store
	if got := nilStore.Apply(in); got != in {
		t.Fatalf("nil store changed text: %q", got)
	}
}

func TestReplaceValidatesAndDeduplicates(t *testing.T) {
	s, _ := New("")
	rules := []Rule{
		{From: "甲", To: "A"},
		{From: "甲", To: "B"}, // duplicate From -> first wins
		{From: "", To: "X"},  // empty From -> dropped
		{From: "同", To: "同"}, // identity -> dropped
		{From: " 乙 ", To: "Y"},
	}
	if err := s.Replace(rules); err != nil {
		t.Fatal(err)
	}
	list := s.List()
	if len(list) != 2 {
		t.Fatalf("rules = %d, want 2: %+v", len(list), list)
	}
	if s.Apply("甲乙") != "AY" {
		t.Fatalf("unexpected apply: %q", s.Apply("甲乙"))
	}
}

func TestPersistenceAcrossReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vocabulary.json")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put("呐", "呢"); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("哦", "噢"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("哦"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	list := reloaded.List()
	if len(list) != 1 || list[0].From != "呐" || list[0].To != "呢" {
		t.Fatalf("reloaded rules = %+v", list)
	}
}

func TestCorruptFileReportsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vocabulary.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err == nil {
		t.Fatal("corrupt rule file must be reported")
	}
}

func TestApplyTranscriptOnlyTouchesText(t *testing.T) {
	s, _ := New("")
	_ = s.Put("蓝", "篮")
	tr := &infer.Transcript{
		Text: "蓝色",
		Segments: []infer.Segment{
			{Start: 1, End: 2, Speaker: "spk_0", Text: "蓝色球"},
		},
		AudioEvents: []infer.AudioEvent{{Start: 0, End: 3, Tags: []infer.AudioEventTag{{Label: "Speech", Score: 0.9}}}},
	}
	s.ApplyTranscript(tr)
	if tr.Text != "篮色" || tr.Segments[0].Text != "篮色球" {
		t.Fatalf("text not corrected: %+v", tr)
	}
	if tr.Segments[0].Start != 1 || tr.Segments[0].End != 2 || tr.Segments[0].Speaker != "spk_0" {
		t.Fatalf("segment metadata changed: %+v", tr.Segments[0])
	}
	if len(tr.AudioEvents) != 1 || tr.AudioEvents[0].Tags[0].Label != "Speech" {
		t.Fatalf("audio events changed: %+v", tr.AudioEvents)
	}
}
