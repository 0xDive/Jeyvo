package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDispatchPreservesPrecedence(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/recordings/123/chat", nil)
	w := httptest.NewRecorder()
	var calls []string
	first := func(w http.ResponseWriter, r *http.Request) bool {
		calls = append(calls, "specific")
		w.WriteHeader(http.StatusAccepted)
		return true
	}
	second := func(w http.ResponseWriter, r *http.Request) bool {
		calls = append(calls, "generic")
		w.WriteHeader(http.StatusTeapot)
		return true
	}
	if !Dispatch(w, r, first, second) || w.Code != http.StatusAccepted {
		t.Fatalf("specific handler was not selected: %d", w.Code)
	}
	if len(calls) != 1 || calls[0] != "specific" {
		t.Fatalf("unexpected calls: %v", calls)
	}
}

func TestDispatchUnmatchedDoesNotWrite(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/missing", nil)
	w := httptest.NewRecorder()
	if Dispatch(w, r, nil, func(http.ResponseWriter, *http.Request) bool { return false }) {
		t.Fatal("unmatched route must return false")
	}
	if w.Body.Len() != 0 || w.Code != http.StatusOK {
		t.Fatalf("unmatched route wrote to response: %d %s", w.Code, w.Body.String())
	}
}
