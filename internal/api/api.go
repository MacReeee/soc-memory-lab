// Package api exposes the two verbs over HTTP/JSON. The wire format is
// the same shape an Agent tool call would use, so the HTTP layer can be
// swapped for MCP later without touching the core.
package api

import (
	"encoding/json"
	"net/http"

	"soc-memory-lab/internal/memory"
)

type rememberRequest struct {
	Memory memory.Memory `json:"memory"`
	Keys   []memory.Key  `json:"keys"`
}

type recallRequest struct {
	Keys  []memory.Key `json:"keys"`
	Limit int          `json:"limit,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// Handler returns the HTTP routes: POST /remember, POST /recall,
// GET /healthz.
func Handler(store memory.Store) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("POST /remember", func(w http.ResponseWriter, r *http.Request) {
		var req rememberRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		id, err := store.Remember(req.Memory, req.Keys)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	})

	mux.HandleFunc("POST /recall", func(w http.ResponseWriter, r *http.Request) {
		var req recallRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		results := store.Recall(req.Keys, req.Limit)
		if results == nil {
			results = []memory.Result{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	})

	return mux
}
