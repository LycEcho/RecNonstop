package infer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBuildAskMaterialNumbersAndClocks(t *testing.T) {
	got := buildAskMaterial([]AskSource{
		{Index: 1, Start: 5, Text: "第一句"},
		{Index: 2, Start: 72, Text: "第二句"},
		{Index: 3, Start: 3661, Text: "第三句"},
	})
	for _, want := range []string{"[1] 00:05：第一句", "[2] 01:12：第二句", "[3] 1:01:01：第三句"} {
		if !strings.Contains(got, want) {
			t.Fatalf("material missing %q: %q", want, got)
		}
	}
}

func TestAskGroundsInSourcesAndCites(t *testing.T) {
	var seenSystem, seenUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ResponseFormat != nil {
			t.Errorf("ask must not request JSON mode: %+v", req.ResponseFormat)
		}
		if len(req.Messages) == 2 {
			seenSystem = req.Messages[0].Content
			seenUser = req.Messages[1].Content
		}
		answer := `周五之前交付 [1]，库存还差 4 件 [2]。`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": answer}}},
		})
	}))
	defer srv.Close()
	c := NewLMStudio(srv.URL, "", "test", "", 1024, 0, time.Second, true)
	got, err := c.Ask(context.Background(), "什么时候交付？", []AskSource{
		{Index: 1, Start: 0, Text: "周五之前交付"},
		{Index: 2, Start: 30, Text: "库存还差 4 件"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != `周五之前交付 [1]，库存还差 4 件 [2]。` {
		t.Fatalf("answer = %q", got)
	}
	if !strings.Contains(seenSystem, "没有记录到") || !strings.Contains(seenSystem, "不要编造") {
		t.Fatalf("system prompt lacks grounding rules: %q", seenSystem)
	}
	if !strings.Contains(seenUser, "问题：什么时候交付？") || !strings.Contains(seenUser, "[1] 00:00：周五之前交付") {
		t.Fatalf("user prompt lost question or sources: %q", seenUser)
	}
}

func TestAskEmptySourcesSkipsModel(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()
	c := NewLMStudio(srv.URL, "", "test", "", 1024, 0, time.Second, false)
	got, err := c.Ask(context.Background(), "问题？", nil)
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("must not call model with no sources")
	}
	if !strings.Contains(got, "没有记录到") {
		t.Fatalf("unexpected empty answer: %q", got)
	}
}

func TestAskEmptyQuestionRejected(t *testing.T) {
	c := NewLMStudio("http://127.0.0.1:1", "", "test", "", 1024, 0, time.Second, false)
	if _, err := c.Ask(context.Background(), "   ", []AskSource{{Index: 1, Text: "x"}}); err == nil {
		t.Fatal("empty question must be rejected")
	}
}
