// Package memory is the core of the lab: an experience body stored once,
// plus many keys (an inverted index) pointing at it.
//
// The public surface is deliberately tiny and stable from day one:
// Remember and Recall. Everything else (normalization, embeddings,
// concept paths, governance) is an index or a policy behind these two
// verbs, added version by version when a weakness forces it.
package memory

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Key is one index entry pointing at a Memory. A single experience hangs
// on many keys at once (attacker IP, victim host, rule id, process,
// ATT&CK technique, ...) because knowledge is multi-parent: it cannot be
// filed under one tree node without losing the other ways back to it.
type Key struct {
	Type  string `json:"type"`           // ip, hostname, rule_id, process, technique, domain, hash, username, severity, ...
	Value string `json:"value"`          // the observable itself
	Role  string `json:"role,omitempty"` // attacker, victim, benign, ... (optional)
}

// Memory is the experience body. It exists exactly once; keys are a
// derived index over it and can always be rebuilt from the bodies.
type Memory struct {
	ID           string    `json:"id,omitempty"`
	Verdict      string    `json:"verdict"`   // e.g. malicious / benign / false_positive
	Rationale    string    `json:"rationale"` // why, in one or two sentences
	SourceCaseID string    `json:"source_case_id,omitempty"`
	Text         string    `json:"text,omitempty"` // original narrative, kept verbatim
	CreatedAt    time.Time `json:"created_at,omitempty"`
	Keys         []Key     `json:"keys,omitempty"` // filled in on Recall results
}

// MatchedKey explains one key hit inside a Result: recall must show its
// work, so a caller can tell an exact precedent from a weak resemblance.
type MatchedKey struct {
	Key    Key     `json:"key"`
	Weight float64 `json:"weight"`
}

// Result is one recalled precedent with its score and hit explanation.
type Result struct {
	Memory  Memory       `json:"memory"`
	Score   float64      `json:"score"`
	Matched []MatchedKey `json:"matched"`
}

// Store is the storage contract. v0 ships an in-memory implementation;
// the next step is PostgreSQL with two tables (memories / memory_keys)
// behind this same interface.
type Store interface {
	Remember(mem Memory, keys []Key) (string, error)
	Recall(keys []Key, limit int) []Result
}

// Weights is the field-weighted similarity table used by Recall.
// Magnitudes follow the AiSOC precedent.py experiment: strong identifiers
// (rule id, file hash) outweigh context (host, user, process), which
// outweighs weak signals (IP, severity). Tune against eval/, not by feel.
var Weights = map[string]float64{
	"rule_id":   3.0,
	"hash":      3.0,
	"hostname":  2.0,
	"username":  2.0,
	"process":   2.0,
	"technique": 2.0,
	"domain":    1.5,
	"ip":        1.0,
	"severity":  0.5,
}

const defaultWeight = 1.0

func weightOf(keyType string) float64 {
	if w, ok := Weights[keyType]; ok {
		return w
	}
	return defaultWeight
}

// normalize is intentionally minimal in v0: trim space and fold case for
// the types where case carries no meaning. Anything smarter (aliases,
// defanged indicators, IDN, IP canonicalization) is v1, driven by eval
// failures rather than speculation.
func normalize(k Key) Key {
	k.Type = strings.ToLower(strings.TrimSpace(k.Type))
	k.Value = strings.TrimSpace(k.Value)
	k.Role = strings.ToLower(strings.TrimSpace(k.Role))
	switch k.Type {
	case "domain", "hostname", "process", "username", "hash", "rule_id", "technique":
		k.Value = strings.ToLower(k.Value)
	}
	return k
}

// MemStore is the v0 in-memory Store: bodies in a map, keys as an
// inverted index from (type, value) to the memories carrying that key.
type MemStore struct {
	mu     sync.RWMutex
	seq    int
	bodies map[string]*Memory
	keysOf map[string][]Key
	index  map[string]map[string]struct{} // "type\x00value" -> set of memory ids
}

func NewMemStore() *MemStore {
	return &MemStore{
		bodies: make(map[string]*Memory),
		keysOf: make(map[string][]Key),
		index:  make(map[string]map[string]struct{}),
	}
}

func indexKey(k Key) string { return k.Type + "\x00" + k.Value }

// Remember stores one experience body and hangs it on the given keys.
// The body is stored once no matter how many keys point at it.
func (s *MemStore) Remember(mem Memory, keys []Key) (string, error) {
	if strings.TrimSpace(mem.Verdict) == "" {
		return "", fmt.Errorf("verdict is required")
	}
	if len(keys) == 0 {
		return "", fmt.Errorf("at least one key is required: an experience with no key can never be recalled")
	}
	norm := make([]Key, 0, len(keys))
	seen := make(map[Key]struct{})
	for _, k := range keys {
		k = normalize(k)
		if k.Type == "" || k.Value == "" {
			return "", fmt.Errorf("key type and value are required, got %+v", k)
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		norm = append(norm, k)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if mem.ID == "" {
		s.seq++
		mem.ID = fmt.Sprintf("mem-%06d", s.seq)
	}
	if _, exists := s.bodies[mem.ID]; exists {
		return "", fmt.Errorf("memory %q already exists", mem.ID)
	}
	if mem.CreatedAt.IsZero() {
		mem.CreatedAt = time.Now().UTC()
	}
	stored := mem
	stored.Keys = nil
	s.bodies[mem.ID] = &stored
	s.keysOf[mem.ID] = norm
	for _, k := range norm {
		ik := indexKey(k)
		if s.index[ik] == nil {
			s.index[ik] = make(map[string]struct{})
		}
		s.index[ik][mem.ID] = struct{}{}
	}
	return mem.ID, nil
}

// Recall returns precedents ranked by field-weighted key overlap.
// No hit means an empty result: v0 never pads with weak guesses, because
// "we have no precedent for this" is itself a useful, honest answer.
// Fuzzy and semantic channels arrive in v1, clearly labelled as such.
func (s *MemStore) Recall(keys []Key, limit int) []Result {
	if limit <= 0 {
		limit = 3
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	scores := make(map[string]float64)
	matched := make(map[string][]MatchedKey)
	for _, qk := range keys {
		qk = normalize(qk)
		for id := range s.index[indexKey(qk)] {
			w := weightOf(qk.Type)
			// Same observable in a different role (attacker vs victim)
			// is related but weaker evidence: half weight.
			for _, mk := range s.keysOf[id] {
				if mk.Type == qk.Type && mk.Value == qk.Value {
					if qk.Role != "" && mk.Role != "" && qk.Role != mk.Role {
						w *= 0.5
					}
					break
				}
			}
			scores[id] += w
			matched[id] = append(matched[id], MatchedKey{Key: qk, Weight: w})
		}
	}

	results := make([]Result, 0, len(scores))
	for id, score := range scores {
		mem := *s.bodies[id]
		mem.Keys = append([]Key(nil), s.keysOf[id]...)
		m := matched[id]
		sort.Slice(m, func(i, j int) bool { return m[i].Weight > m[j].Weight })
		results = append(results, Result{Memory: mem, Score: score, Matched: m})
	}
	// Deterministic order: score desc, then newest first, then id.
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if !results[i].Memory.CreatedAt.Equal(results[j].Memory.CreatedAt) {
			return results[i].Memory.CreatedAt.After(results[j].Memory.CreatedAt)
		}
		return results[i].Memory.ID < results[j].Memory.ID
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}
