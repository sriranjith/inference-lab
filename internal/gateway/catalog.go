package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"time"
)

// Platform API paths the gateway reads through its Catalog.
const (
	readyCatalogPath = "/api/catalog/ready"
	fullCatalogPath  = "/api/catalog/models"
	loadTimeout      = 2 * time.Second
)

// Load is the queue depth reported by a runtime.
type Load struct{ Waiting, Running float64 }

// Catalog is the model state the gateway routes on.
type Catalog interface {
	// ReadyModels returns the IDs of models that can serve now.
	ReadyModels(ctx context.Context) (map[string]bool, error)
	// WakeableModels returns dynamically loaded models that are suspended or
	// starting and can serve once a request arrives.
	WakeableModels(ctx context.Context) map[string]bool
	// ModelIDs returns every registered model ID.
	ModelIDs(ctx context.Context) (map[string]bool, error)
	// RuntimeLoad returns the queue depth of a model's runtime.
	RuntimeLoad(ctx context.Context, id string) (Load, bool)
}

// HandlerCatalog reads model state by issuing in-process requests to the
// platform API handler. Requests inherit the caller's context, so visibility
// rules for public callers apply to routing decisions too.
type HandlerCatalog struct {
	Handler http.Handler
}

type catalogEntry struct {
	Model struct {
		ID string `json:"id"`
	} `json:"model"`
	Status  string `json:"status"`
	Dynamic bool   `json:"dynamicLoading"`
}

func (c HandlerCatalog) entries(ctx context.Context, path string) ([]catalogEntry, error) {
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx))
	if rec.Code != http.StatusOK {
		return nil, errors.New("catalog unavailable")
	}
	var entries []catalogEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		return nil, errors.New("invalid catalog")
	}
	return entries, nil
}

func ids(entries []catalogEntry, keep func(catalogEntry) bool) map[string]bool {
	out := make(map[string]bool, len(entries))
	for _, e := range entries {
		if keep == nil || keep(e) {
			out[e.Model.ID] = true
		}
	}
	return out
}

// ReadyModels implements Catalog.
func (c HandlerCatalog) ReadyModels(ctx context.Context) (map[string]bool, error) {
	entries, err := c.entries(ctx, readyCatalogPath)
	if err != nil {
		return nil, err
	}
	return ids(entries, nil), nil
}

// WakeableModels implements Catalog.
func (c HandlerCatalog) WakeableModels(ctx context.Context) map[string]bool {
	entries, err := c.entries(ctx, fullCatalogPath)
	if err != nil {
		return nil
	}
	return ids(entries, func(e catalogEntry) bool {
		return e.Dynamic && (e.Status == "SUSPENDED" || e.Status == "DEPLOYING")
	})
}

// ModelIDs implements Catalog.
func (c HandlerCatalog) ModelIDs(ctx context.Context) (map[string]bool, error) {
	entries, err := c.entries(ctx, fullCatalogPath)
	if err != nil {
		return nil, err
	}
	return ids(entries, nil), nil
}

// RuntimeLoad implements Catalog.
func (c HandlerCatalog) RuntimeLoad(ctx context.Context, id string) (Load, bool) {
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/models/"+id+"/metrics", nil).WithContext(ctx))
	var data struct {
		Values map[string]float64 `json:"values"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &data) != nil {
		return Load{}, false
	}
	waiting, hasWaiting := data.Values["requestsWaiting"]
	running, hasRunning := data.Values["requestsRunning"]
	if !hasWaiting || !hasRunning || !finiteNonNegative(waiting) || !finiteNonNegative(running) {
		return Load{}, false
	}
	return Load{Waiting: waiting, Running: running}, true
}

func finiteNonNegative(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

// collectLoads queries every ready target concurrently. It requires a
// complete snapshot so an unavailable target is not mistaken for idle.
func collectLoads(parent context.Context, catalog Catalog, targets []string, ready map[string]bool) (map[string]Load, bool) {
	ctx, cancel := context.WithTimeout(parent, loadTimeout)
	defer cancel()
	type result struct {
		target string
		load   Load
		ok     bool
	}
	results := make(chan result, len(targets))
	count := 0
	for _, target := range targets {
		if !ready[target] {
			continue
		}
		count++
		go func(id string) {
			load, ok := catalog.RuntimeLoad(ctx, id)
			results <- result{id, load, ok}
		}(target)
	}
	loads := make(map[string]Load, count)
	for range count {
		select {
		case r := <-results:
			if !r.ok {
				return nil, false
			}
			loads[r.target] = r.load
		case <-ctx.Done():
			return nil, false
		}
	}
	return loads, true
}
