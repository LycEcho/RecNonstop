package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"warehouse-audio/internal/infer"
	"warehouse-audio/internal/job"
	"warehouse-audio/internal/vocab"
)

type captureAsker struct {
	question string
	sources  []infer.AskSource
	answer   string
}

func (c *captureAsker) Ask(_ context.Context, question string, sources []infer.AskSource) (string, error) {
	c.question, c.sources = question, sources
	return c.answer, nil
}

func newAskTestServer(t *testing.T) (*Server, *job.Store, *captureAsker) {
	t.Helper()
	dir := t.TempDir()
	js, err := job.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	asker := &captureAsker{answer: "周五交付 [1]。"}
	srv := &Server{Store: js, Asker: asker}
	return srv, js, asker
}

func TestAdminAskGroundsInStoredSegments(t *testing.T) {
	srv, js, asker := newAskTestServer(t)
	_, _ = js.CreateFull(&job.Job{ID: "j_relevant", Status: job.StatusDone,
		Result: &job.Result{Segments: []job.Segment{
			{Start: 3, Speaker: "spk_0", Text: "周五之前交付"},
			{Start: 9, Speaker: "spk_1", Text: "无关的环境音描述"},
		}}})
	_, _ = js.CreateFull(&job.Job{ID: "j_other", Status: job.StatusDone,
		Result: &job.Result{Segments: []job.Segment{{Start: 0, Text: "另一段交付记录"}}}})

	// "周五交付" -> bigrams 周五/五交/交付; the relevant segment matches 周五
	// and 交付 (2 hits), the other only 交付 (1 hit), so relevance must win
	// over recency.
	body := strings.NewReader(`{"question":"周五交付"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/ask", body)
	req.RemoteAddr = "127.0.0.1:5555"
	out := httptest.NewRecorder()
	srv.Handler().ServeHTTP(out, req)
	if out.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", out.Code, out.Body.String())
	}
	if asker.question != "周五交付" {
		t.Fatalf("question = %q", asker.question)
	}
	if len(asker.sources) == 0 {
		t.Fatal("no sources passed to model")
	}
	// Relevant excerpt must be ranked first and numbered from 1.
	if asker.sources[0].Text != "周五之前交付" || asker.sources[0].Index != 1 || asker.sources[0].JobID != "j_relevant" {
		t.Fatalf("top source = %+v", asker.sources[0])
	}
	for i, s := range asker.sources {
		if s.Index != i+1 {
			t.Fatalf("source index %d = %d", i, s.Index)
		}
	}
	var resp askResponse
	if err := json.Unmarshal(out.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Answer == "" || len(resp.Sources) != len(asker.sources) {
		t.Fatalf("response = %+v", resp)
	}
}

func TestAdminAskLocalOnly(t *testing.T) {
	srv, _, _ := newAskTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/ask", strings.NewReader(`{"question":"测试"}`))
	req.RemoteAddr = "192.168.1.100:5555" // non-loopback
	out := httptest.NewRecorder()
	srv.Handler().ServeHTTP(out, req)
	if out.Code != http.StatusForbidden {
		t.Fatalf("remote admin ask status=%d, want 403", out.Code)
	}
}

func TestAdminAskQuestionValidation(t *testing.T) {
	srv, _, asker := newAskTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/ask", strings.NewReader(`{"question":"   "}`))
	req.RemoteAddr = "127.0.0.1:5555"
	out := httptest.NewRecorder()
	srv.Handler().ServeHTTP(out, req)
	if out.Code != http.StatusBadRequest {
		t.Fatalf("blank question status=%d", out.Code)
	}
	if asker.question != "" {
		t.Fatal("model called for blank question")
	}
}

func TestAdminAskBoundsMaterial(t *testing.T) {
	srv, js, asker := newAskTestServer(t)
	big := strings.Repeat("交付材料很长。", 200)
	segs := make([]job.Segment, 60)
	for i := range segs {
		segs[i] = job.Segment{Start: float64(i), Text: big}
	}
	_, _ = js.CreateFull(&job.Job{ID: "j_big", Status: job.StatusDone, Result: &job.Result{Segments: segs}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/ask", strings.NewReader(`{"question":"交付"}`))
	req.RemoteAddr = "127.0.0.1:5555"
	out := httptest.NewRecorder()
	srv.Handler().ServeHTTP(out, req)
	if out.Code != http.StatusOK {
		t.Fatalf("status=%d", out.Code)
	}
	if len(asker.sources) > askMaxSources || len(asker.sources) == 0 {
		t.Fatalf("sources = %d, want 1..%d", len(asker.sources), askMaxSources)
	}
	total := 0
	for _, s := range asker.sources {
		total += len([]rune(s.Text))
	}
	if total > askMaxRunes+len(asker.sources) { // allow truncation ellipsis
		t.Fatalf("material runes = %d exceeds bound %d", total, askMaxRunes)
	}
}

func TestAdminVocabularyRoute(t *testing.T) {
	dir := t.TempDir()
	vs, err := vocab.New(filepath.Join(dir, "vocabulary.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{Corrections: vs}

	put := httptest.NewRequest(http.MethodPut, "/api/v1/admin/vocabulary", strings.NewReader(`{"from":"蓝","to":"篮"}`))
	put.RemoteAddr = "127.0.0.1:5555"
	out := httptest.NewRecorder()
	srv.Handler().ServeHTTP(out, put)
	if out.Code != http.StatusOK {
		t.Fatalf("put status=%d body=%s", out.Code, out.Body.String())
	}

	get := httptest.NewRequest(http.MethodGet, "/api/v1/admin/vocabulary", nil)
	get.RemoteAddr = "127.0.0.1:5555"
	out = httptest.NewRecorder()
	srv.Handler().ServeHTTP(out, get)
	if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"from":"蓝"`) {
		t.Fatalf("get status=%d body=%s", out.Code, out.Body.String())
	}
}
