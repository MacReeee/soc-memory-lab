package memory

import (
	"fmt"
	"sync"
	"testing"
)

func mustRemember(t *testing.T, s Store, mem Memory, keys []Key) string {
	t.Helper()
	id, err := s.Remember(mem, keys)
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	return id
}

func TestRememberRecallExact(t *testing.T) {
	s := NewMemStore()
	id := mustRemember(t, s,
		Memory{Verdict: "malicious", Rationale: "known C2", SourceCaseID: "case-1"},
		[]Key{{Type: "ip", Value: "203.0.113.7", Role: "attacker"}, {Type: "rule_id", Value: "rule-1"}})
	if id == "" {
		t.Fatal("empty id")
	}
	got := s.Recall([]Key{{Type: "ip", Value: "203.0.113.7", Role: "attacker"}}, 3)
	if len(got) != 1 || got[0].Memory.ID != id {
		t.Fatalf("recall = %+v, want the one memory %s", got, id)
	}
	if got[0].Score != Weights["ip"] {
		t.Fatalf("score = %v, want ip weight %v", got[0].Score, Weights["ip"])
	}
	if len(got[0].Matched) != 1 || got[0].Matched[0].Key.Value != "203.0.113.7" {
		t.Fatalf("matched explanation missing: %+v", got[0].Matched)
	}
	if len(got[0].Memory.Keys) != 2 {
		t.Fatalf("result should carry all keys of the body, got %+v", got[0].Memory.Keys)
	}
}

func TestRecallNoHitReturnsEmpty(t *testing.T) {
	s := NewMemStore()
	mustRemember(t, s, Memory{Verdict: "malicious"},
		[]Key{{Type: "domain", Value: "evil.example.com", Role: "attacker"}})
	// One character changed: v0 exact matching must honestly miss.
	if got := s.Recall([]Key{{Type: "domain", Value: "evilx.example.com"}}, 3); len(got) != 0 {
		t.Fatalf("expected empty result, got %+v", got)
	}
	if got := s.Recall(nil, 3); len(got) != 0 {
		t.Fatalf("expected empty result for no keys, got %+v", got)
	}
}

func TestWeightedRanking(t *testing.T) {
	s := NewMemStore()
	// Weak precedent: shares only the IP.
	weak := mustRemember(t, s, Memory{Verdict: "benign"},
		[]Key{{Type: "ip", Value: "198.51.100.9", Role: "attacker"}})
	// Strong precedent: shares rule id + hostname.
	strong := mustRemember(t, s, Memory{Verdict: "malicious"},
		[]Key{{Type: "ip", Value: "198.51.100.9", Role: "attacker"},
			{Type: "rule_id", Value: "rule-9"},
			{Type: "hostname", Value: "ws-9", Role: "victim"}})

	got := s.Recall([]Key{
		{Type: "ip", Value: "198.51.100.9", Role: "attacker"},
		{Type: "rule_id", Value: "rule-9"},
		{Type: "hostname", Value: "ws-9", Role: "victim"},
	}, 3)
	if len(got) != 2 || got[0].Memory.ID != strong || got[1].Memory.ID != weak {
		t.Fatalf("ranking wrong: %+v", got)
	}
	want := Weights["ip"] + Weights["rule_id"] + Weights["hostname"]
	if got[0].Score != want {
		t.Fatalf("strong score = %v, want %v", got[0].Score, want)
	}
}

func TestRoleMismatchHalfWeight(t *testing.T) {
	s := NewMemStore()
	mustRemember(t, s, Memory{Verdict: "malicious"},
		[]Key{{Type: "ip", Value: "192.0.2.5", Role: "attacker"}})
	got := s.Recall([]Key{{Type: "ip", Value: "192.0.2.5", Role: "victim"}}, 3)
	if len(got) != 1 || got[0].Score != Weights["ip"]*0.5 {
		t.Fatalf("role mismatch should halve the weight, got %+v", got)
	}
}

func TestRememberValidation(t *testing.T) {
	s := NewMemStore()
	if _, err := s.Remember(Memory{}, []Key{{Type: "ip", Value: "1.2.3.4"}}); err == nil {
		t.Fatal("missing verdict should fail")
	}
	if _, err := s.Remember(Memory{Verdict: "benign"}, nil); err == nil {
		t.Fatal("no keys should fail: unreachable experience")
	}
	id := mustRemember(t, s, Memory{ID: "fixed", Verdict: "benign"},
		[]Key{{Type: "ip", Value: "1.2.3.4"}})
	if _, err := s.Remember(Memory{ID: id, Verdict: "benign"},
		[]Key{{Type: "ip", Value: "5.6.7.8"}}); err == nil {
		t.Fatal("duplicate id should fail")
	}
}

func TestCaseInsensitiveTypes(t *testing.T) {
	s := NewMemStore()
	mustRemember(t, s, Memory{Verdict: "malicious"},
		[]Key{{Type: "Domain", Value: "EVIL.Example.COM"}})
	if got := s.Recall([]Key{{Type: "domain", Value: "evil.example.com"}}, 3); len(got) != 1 {
		t.Fatalf("case folding failed: %+v", got)
	}
}

func TestConcurrentRememberRecall(t *testing.T) {
	s := NewMemStore()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, err := s.Remember(
					Memory{Verdict: "benign", Rationale: fmt.Sprintf("g%d-%d", g, i)},
					[]Key{{Type: "rule_id", Value: fmt.Sprintf("rule-%d", g)},
						{Type: "hostname", Value: fmt.Sprintf("ws-%d-%d", g, i)}})
				if err != nil {
					t.Error(err)
					return
				}
				_ = s.Recall([]Key{{Type: "rule_id", Value: fmt.Sprintf("rule-%d", g)}}, 3)
			}
		}(g)
	}
	wg.Wait()
	if got := s.Recall([]Key{{Type: "rule_id", Value: "rule-3"}}, 100); len(got) != 50 {
		t.Fatalf("expected 50 memories for rule-3, got %d", len(got))
	}
}
