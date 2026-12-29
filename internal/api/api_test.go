package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"soc-memory-lab/internal/memory"
)

func TestRememberRecallOverHTTP(t *testing.T) {
	h := Handler(memory.NewMemStore())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d", rec.Code)
	}

	body := `{"memory":{"verdict":"false_positive","rationale":"backup job","source_case_id":"case-9"},
		"keys":[{"type":"rule_id","value":"rule-9"},{"type":"process","value":"backup.exe"}]}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/remember", strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("remember = %d: %s", rec.Code, rec.Body)
	}
	var created map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created["id"] == "" {
		t.Fatalf("remember response = %s", rec.Body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/recall",
		strings.NewReader(`{"keys":[{"type":"rule_id","value":"rule-9"}],"limit":3}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("recall = %d: %s", rec.Code, rec.Body)
	}
	var out struct {
		Results []memory.Result `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 || out.Results[0].Memory.ID != created["id"] {
		t.Fatalf("recall results = %+v", out.Results)
	}

	// No hit: empty array, not null, not padded guesses.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/recall",
		strings.NewReader(`{"keys":[{"type":"ip","value":"203.0.113.99"}]}`)))
	if !strings.Contains(rec.Body.String(), `"results":[]`) {
		t.Fatalf("empty recall should be [], got %s", rec.Body)
	}

	// Bad input is a 400, not a 500.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/remember", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid remember = %d, want 400", rec.Code)
	}
}
