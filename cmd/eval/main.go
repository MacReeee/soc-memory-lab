// Command eval runs the synthetic evaluation set in eval/cases.json
// against a fresh in-memory store and reports recall@1 / recall@3.
//
// The dataset is deliberately adversarial to v0: it contains cases v0 is
// expected to fail (a domain with one character changed). Those failures
// are the spec for v1, so they are counted and printed, not hidden.
//
//	go run ./cmd/eval                 # reads eval/cases.json
//	go run ./cmd/eval path/to.json
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"soc-memory-lab/internal/memory"
)

type evalMemory struct {
	Memory memory.Memory `json:"memory"`
	Keys   []memory.Key  `json:"keys"`
}

type evalQuery struct {
	Name     string       `json:"name"`
	Keys     []memory.Key `json:"keys"`
	ExpectID string       `json:"expect_id"` // "" means: expect no hit
}

type dataset struct {
	Memories []evalMemory `json:"memories"`
	Queries  []evalQuery  `json:"queries"`
}

func main() {
	path := "eval/cases.json"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var ds dataset
	if err := json.Unmarshal(raw, &ds); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	store := memory.NewMemStore()
	for _, m := range ds.Memories {
		if _, err := store.Remember(m.Memory, m.Keys); err != nil {
			fmt.Fprintf(os.Stderr, "remember %s: %v\n", m.Memory.ID, err)
			os.Exit(1)
		}
	}

	var labelled, hit1, hit3, emptyQueries, emptyOK int
	for _, q := range ds.Queries {
		results := store.Recall(q.Keys, 3)
		if q.ExpectID == "" {
			emptyQueries++
			if len(results) == 0 {
				emptyOK++
			} else {
				fmt.Printf("MISS(empty) %-28s expected no hit, got %s (score %.1f)\n",
					q.Name, results[0].Memory.ID, results[0].Score)
			}
			continue
		}
		labelled++
		rank := 0
		for i, r := range results {
			if r.Memory.ID == q.ExpectID {
				rank = i + 1
				break
			}
		}
		switch {
		case rank == 1:
			hit1++
			hit3++
		case rank > 1:
			hit3++
			fmt.Printf("rank%d       %-28s expected %s\n", rank, q.Name, q.ExpectID)
		default:
			fmt.Printf("MISS        %-28s expected %s, got %d result(s)\n", q.Name, q.ExpectID, len(results))
		}
	}

	fmt.Printf("\nmemories=%d queries=%d (labelled=%d, expect-empty=%d)\n",
		len(ds.Memories), len(ds.Queries), labelled, emptyQueries)
	if labelled > 0 {
		fmt.Printf("recall@1 = %d/%d = %.3f\n", hit1, labelled, float64(hit1)/float64(labelled))
		fmt.Printf("recall@3 = %d/%d = %.3f\n", hit3, labelled, float64(hit3)/float64(labelled))
	}
	if emptyQueries > 0 {
		fmt.Printf("expect-empty correct = %d/%d\n", emptyOK, emptyQueries)
	}
}
