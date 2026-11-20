// Package vocab stores user-curated ASR correction rules.
//
// Rules are plain "from -> to" string replacements applied to transcripts after
// recognition and before they are stored. They are data, not model output: a
// rule never adds a fact that was not in the recognized text, it only fixes a
// spelling the user has confirmed. The store file lives under storage.dir and
// is injected by config, so real corrections never enter the public repo.
package vocab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"warehouse-audio/internal/infer"
)

// Rule replaces every occurrence of From with To in recognized text.
// From must be non-empty and different from To; To may be empty to drop a
// spurious token.
type Rule struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Store is a thread-safe, file-backed rule set. A Store with an empty path is
// disabled and is a no-op.
type Store struct {
	mu    sync.RWMutex
	path  string
	rules []Rule
}

// New loads rules from path. A missing file yields an empty store. A corrupt
// file is reported so the caller can disable corrections and log the reason
// instead of silently running with an unexpected rule set.
func New(path string) (*Store, error) {
	s := &Store{path: path}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return s, nil
	}
	var rules []Rule
	if err := json.Unmarshal(b, &rules); err != nil {
		return nil, err
	}
	for _, r := range rules {
		if valid(r) && !duplicate(s.rules, r.From) {
			s.rules = append(s.rules, r)
		}
	}
	s.sortLocked()
	return s, nil
}

func valid(r Rule) bool {
	return r.From != "" && r.From != r.To
}

func duplicate(rules []Rule, from string) bool {
	for _, r := range rules {
		if r.From == from {
			return true
		}
	}
	return false
}

// sortLocked orders longer From values first so overlapping rules are
// deterministic (e.g. "人工智能" wins over "人工"). Ties are by From text.
func (s *Store) sortLocked() {
	sort.Slice(s.rules, func(i, j int) bool {
		li, lj := len([]rune(s.rules[i].From)), len([]rune(s.rules[j].From))
		if li != lj {
			return li > lj
		}
		return s.rules[i].From < s.rules[j].From
	})
}

// List returns a copy of the rules in application order.
func (s *Store) List() []Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Rule, len(s.rules))
	copy(out, s.rules)
	return out
}

// Replace replaces the whole rule set and persists it atomically.
func (s *Store) Replace(rules []Rule) error {
	clean := make([]Rule, 0, len(rules))
	seen := make(map[string]bool, len(rules))
	for _, r := range rules {
		r.From = strings.TrimSpace(r.From)
		if !valid(r) || seen[r.From] {
			continue
		}
		seen[r.From] = true
		clean = append(clean, r)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.rules
	s.rules = clean
	s.sortLocked()
	if err := s.saveLocked(); err != nil {
		s.rules = old
		return err
	}
	return nil
}

// Put adds or updates one rule.
func (s *Store) Put(from, to string) error {
	from = strings.TrimSpace(from)
	if !valid(Rule{From: from, To: to}) {
		return os.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.rules
	found := false
	for i := range s.rules {
		if s.rules[i].From == from {
			s.rules[i].To = to
			found = true
			break
		}
	}
	if !found {
		s.rules = append(s.rules, Rule{From: from, To: to})
	}
	s.sortLocked()
	if err := s.saveLocked(); err != nil {
		s.rules = old
		return err
	}
	return nil
}

// Remove deletes one rule by its From value. Removing an absent rule is a
// no-op.
func (s *Store) Remove(from string) error {
	from = strings.TrimSpace(from)
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.rules
	out := s.rules[:0]
	for _, r := range s.rules {
		if r.From != from {
			out = append(out, r)
		}
	}
	s.rules = out
	if err := s.saveLocked(); err != nil {
		s.rules = old
		return err
	}
	return nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.rules, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, s.path)
}

// Apply returns text with all rules applied, longest From first.
func (s *Store) Apply(text string) string {
	if s == nil || text == "" {
		return text
	}
	s.mu.RLock()
	if len(s.rules) == 0 {
		s.mu.RUnlock()
		return text
	}
	pairs := make([]string, 0, len(s.rules)*2)
	for _, r := range s.rules {
		pairs = append(pairs, r.From, r.To)
	}
	s.mu.RUnlock()
	return strings.NewReplacer(pairs...).Replace(text)
}

// ApplyTranscript rewrites both the full text and every segment. Timestamps,
// speakers and acoustic tags are left untouched.
func (s *Store) ApplyTranscript(t *infer.Transcript) {
	if s == nil || t == nil {
		return
	}
	t.Text = s.Apply(t.Text)
	for i := range t.Segments {
		t.Segments[i].Text = s.Apply(t.Segments[i].Text)
	}
}
