package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestErrorEnvelope(t *testing.T) {
	w := httptest.NewRecorder()
	Error(w, http.StatusConflict, "busy")
	if w.Code != http.StatusConflict || w.Header().Get("Content-Type") != "application/json" ||
		strings.TrimSpace(w.Body.String()) != `{"error":{"message":"busy"}}` {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
}

func TestDecodeRejectsInvalidAndOversizedBodies(t *testing.T) {
	var v map[string]any
	for name, body := range map[string]string{
		"invalid":   "{",
		"oversized": `{"a":"` + strings.Repeat("x", MaxBodyBytes) + `"}`,
	} {
		w := httptest.NewRecorder()
		if Decode(w, httptest.NewRequest("POST", "/", strings.NewReader(body)), &v) || w.Code != http.StatusBadRequest {
			t.Errorf("%s: accepted (%d)", name, w.Code)
		}
	}
	w := httptest.NewRecorder()
	if !Decode(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"a":1}`)), &v) || v["a"] != float64(1) {
		t.Fatalf("valid body rejected: %v", v)
	}
}
