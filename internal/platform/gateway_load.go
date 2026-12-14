package platform

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"time"
)

type runtimeLoad struct{ waiting, running float64 }
type loadResult struct {
	target string
	load   runtimeLoad
	ok     bool
}

// The existing metrics API queries one backend selected by the runtime Service.
// Require a complete snapshot so an unavailable target is not mistaken for idle.
func collectRuntimeLoads(parent context.Context, next http.Handler, targets []string, ready map[string]bool) (map[string]runtimeLoad, bool) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	results := make(chan loadResult, len(targets))
	count := 0
	for _, target := range targets {
		if !ready[target] {
			continue
		}
		count++
		go func(id string) {
			req := httptest.NewRequest(http.MethodGet, "/api/admin/models/"+id+"/metrics", nil).WithContext(ctx)
			recorder := httptest.NewRecorder()
			next.ServeHTTP(recorder, req)
			var data struct {
				Values map[string]float64 `json:"values"`
			}
			ok := recorder.Code == http.StatusOK && json.Unmarshal(recorder.Body.Bytes(), &data) == nil
			waiting, hasWaiting := data.Values["requestsWaiting"]
			running, hasRunning := data.Values["requestsRunning"]
			ok = ok && hasWaiting && hasRunning && waiting >= 0 && running >= 0 && !math.IsNaN(waiting) && !math.IsNaN(running) && !math.IsInf(waiting, 0) && !math.IsInf(running, 0)
			results <- loadResult{id, runtimeLoad{waiting, running}, ok}
		}(target)
	}
	loads := make(map[string]runtimeLoad, count)
	for i := 0; i < count; i++ {
		select {
		case result := <-results:
			if !result.ok {
				return nil, false
			}
			loads[result.target] = result.load
		case <-ctx.Done():
			return nil, false
		}
	}
	return loads, true
}
