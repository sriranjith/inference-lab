package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

const maxObservedBytes = 1 << 20

// observer records the status and token usage of a response without
// delaying writes. Streams are parsed incrementally as SSE events.
type observer struct {
	http.ResponseWriter
	status                  int
	stream, done, usageSeen bool
	input, output           uint64
	buffer                  []byte
}

func (w *observer) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *observer) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.observe(p[:n])
	}
	return n, err
}

func (w *observer) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *observer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *observer) observe(p []byte) {
	if len(w.buffer)+len(p) > maxObservedBytes {
		w.buffer = nil
		return
	}
	w.buffer = append(w.buffer, p...)
	if !w.stream {
		return
	}
	for {
		i := bytes.IndexByte(w.buffer, '\n')
		if i < 0 {
			return
		}
		line := strings.TrimSpace(string(w.buffer[:i]))
		w.buffer = w.buffer[i+1:]
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			w.done = true
		} else {
			w.parseUsage([]byte(data))
		}
	}
}

func (w *observer) finish() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if !w.stream {
		w.parseUsage(w.buffer)
	}
}

func (w *observer) parseUsage(b []byte) {
	var x struct {
		Usage *struct {
			Prompt     *int `json:"prompt_tokens"`
			Completion *int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &x) == nil && x.Usage != nil && x.Usage.Prompt != nil && x.Usage.Completion != nil &&
		*x.Usage.Prompt >= 0 && *x.Usage.Completion >= 0 {
		w.input, w.output, w.usageSeen = uint64(*x.Usage.Prompt), uint64(*x.Usage.Completion), true
	}
}
