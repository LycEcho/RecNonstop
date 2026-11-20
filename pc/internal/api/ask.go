package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	"warehouse-audio/internal/infer"
)

// Bounds for the grounded Q&A material. Kept small so a question never
// dominates the shared inference budget or overflows a modest local context.
const (
	askMaxSources  = 40
	askMaxRunes    = 6000
	askSourceRunes = 400
	askTimeout     = 90 * time.Second
)

type askSourceView struct {
	Index   int     `json:"index"`
	JobID   string  `json:"job_id"`
	Start   float64 `json:"start"`
	Speaker string  `json:"speaker,omitempty"`
	Text    string  `json:"text"`
}

type askResponse struct {
	Answer  string          `json:"answer"`
	Sources []askSourceView `json:"sources"`
}

// adminAsk answers a question from stored transcripts only. Local-only via the
// admin wrapper. Sources carry job id + offset so the page can open the exact
// recording segment; the answer itself is plain text with [n] markers.
func (s *Server) adminAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.Asker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "analysis model not configured"})
		return
	}
	var req struct {
		Question string `json:"question"`
	}
	if err := jsonDecodeLimit(r.Body, 4096, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	if req.Question == "" || len([]rune(req.Question)) > 300 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "question must be 1-300 chars"})
		return
	}

	sources := s.selectAskSources(req.Question)
	ctx, cancel := context.WithTimeout(r.Context(), askTimeout)
	defer cancel()
	answer, err := s.Asker.Ask(ctx, req.Question, sources)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	views := make([]askSourceView, len(sources))
	for i, src := range sources {
		views[i] = askSourceView{
			Index: src.Index, JobID: src.JobID, Start: src.Start,
			Speaker: src.Speaker, Text: src.Text,
		}
	}
	writeJSON(w, http.StatusOK, askResponse{Answer: answer, Sources: views})
}

// selectAskSources picks transcript excerpts relevant to the question, with a
// recency fallback. It never invents text: each source is a verbatim segment
// from a completed job. Bounded by count and runes for the local context.
func (s *Server) selectAskSources(question string) []infer.AskSource {
	terms := askTerms(question)
	jobs := s.Store.List(500, "") // newest first
	type candidate struct {
		jobID   string
		start   float64
		speaker string
		text    string
		score   int
		order   int
	}
	cands := make([]candidate, 0)
	order := 0
	for _, j := range jobs {
		if j.Result == nil || j.Kind == "merge" {
			continue // merge repeats source segments; avoid double counting
		}
		for _, seg := range j.Result.Segments {
			text := strings.TrimSpace(seg.Text)
			if text == "" {
				continue
			}
			runes := []rune(text)
			if len(runes) > askSourceRunes {
				text = string(runes[:askSourceRunes]) + "…"
				runes = []rune(text)
			}
			score := 0
			lower := strings.ToLower(text)
			for _, term := range terms {
				score += strings.Count(lower, term)
			}
			cands = append(cands, candidate{
				jobID: j.ID, start: seg.Start, speaker: seg.Speaker,
				text: text, score: score, order: order,
			})
			order++
		}
	}
	// Higher relevance first; on ties, more recent (smaller order) first.
	sort.SliceStable(cands, func(i, k int) bool {
		if cands[i].score != cands[k].score {
			return cands[i].score > cands[k].score
		}
		return cands[i].order < cands[k].order
	})

	out := make([]infer.AskSource, 0, askMaxSources)
	usedRunes := 0
	for _, c := range cands {
		if len(out) >= askMaxSources {
			break
		}
		n := len([]rune(c.text))
		if usedRunes+n > askMaxRunes && len(out) > 0 {
			break
		}
		usedRunes += n
		out = append(out, infer.AskSource{
			Index: len(out) + 1, JobID: c.jobID, Start: c.start,
			Speaker: c.speaker, Text: c.text,
		})
	}
	return out
}

// askTerms extracts matching keys from a question. Chinese is split into
// overlapping bigrams ("交付时间" -> 交付/付时/时间) because a whole CJK run
// rarely appears verbatim in transcript text; latin/digit tokens stay whole.
func askTerms(question string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	var b strings.Builder
	flushCJK := func() {
		rs := []rune(b.String())
		b.Reset()
		if len(rs) == 1 {
			return // a single Chinese char is too generic to score on
		}
		for i := 0; i+1 < len(rs); i++ {
			add(string(rs[i : i+2]))
		}
	}
	flushLatin := func() {
		s := strings.ToLower(b.String())
		b.Reset()
		if len(s) >= 2 {
			add(s)
		}
	}
	mode := 0 // 1 = CJK, 2 = latin/digit
	for _, r := range question {
		m := 0
		switch {
		case unicode.Is(unicode.Han, r):
			m = 1
		case unicode.IsDigit(r) || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			m = 2
		}
		if m == 0 {
			if mode == 1 {
				flushCJK()
			} else if mode == 2 {
				flushLatin()
			}
			mode = 0
			continue
		}
		if mode != 0 && mode != m {
			if mode == 1 {
				flushCJK()
			} else {
				flushLatin()
			}
		}
		mode = m
		b.WriteRune(r)
	}
	if mode == 1 {
		flushCJK()
	} else if mode == 2 {
		flushLatin()
	}
	return out
}

// jsonDecodeLimit decodes a small JSON body with a hard byte cap.
func jsonDecodeLimit(body io.Reader, limit int64, v any) error {
	dec := json.NewDecoder(io.LimitReader(body, limit))
	return dec.Decode(v)
}
