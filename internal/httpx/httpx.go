// Package httpx contains the JSON response conventions of the platform API.
//
// Errors use the OpenAI-compatible envelope {"error":{"message":"..."}} so
// clients can treat platform and model-server errors uniformly.
package httpx

import (
	"encoding/json"
	"net/http"
)

// MaxBodyBytes bounds request bodies decoded by Decode.
const MaxBodyBytes = 1 << 20

// ErrorBody is the error envelope returned by every endpoint.
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail carries a human-readable message.
type ErrorDetail struct {
	Message string `json:"message"`
}

// JSON writes v with the given status code.
func JSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// Error writes an error envelope.
func Error(w http.ResponseWriter, code int, msg string) {
	JSON(w, code, ErrorBody{Error: ErrorDetail{Message: msg}})
}

// Decode reads a bounded JSON request body into v. On failure it writes a
// 400 response and returns false.
func Decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		Error(w, http.StatusBadRequest, "invalid JSON request")
		return false
	}
	return true
}

// Status is a convenience response body for asynchronous operations.
type Status struct {
	Status string `json:"status"`
	ID     string `json:"id,omitempty"`
}
