package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
)

const signalFallback = "least-inflight-fallback"

var errNoTargets = errors.New("no ready targets")

// choose selects a target of a routing group and reserves an in-flight slot;
// callers must release it. It returns the target and the routing signal used.
func (g *Gateway) choose(ctx context.Context, group string, route Route, clientID string, prefix json.RawMessage) (string, string, error) {
	targets := route.Targets
	ready, err := g.catalog.ReadyModels(ctx)
	if err != nil {
		return "", "", err
	}
	if !anyReady(targets, ready) {
		// When every target is cold, route to a dynamically managed one.
		for id := range g.catalog.WakeableModels(ctx) {
			ready[id] = true
		}
	}

	policy := route.Policy
	signal := policy
	if signal == "" {
		signal = PolicyLeastInflight
	}
	var loads map[string]Load
	if policy == PolicyRuntimeQueue {
		var ok bool
		if loads, ok = collectLoads(ctx, g.catalog, targets, ready); !ok {
			policy, signal = PolicyLeastInflight, signalFallback
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if signal == signalFallback {
		g.fallbacks[group]++
	}
	start := g.nextIndex[group] % len(targets)
	if policy == PolicyPriority {
		start = 0
	}
	chosen, chosenIndex := "", start
	best := math.MaxInt
	bestWaiting, bestRunning := math.Inf(1), math.Inf(1)
	var bestHash [32]byte
	for i := range targets {
		idx := (start + i) % len(targets)
		candidate := targets[idx]
		if !ready[candidate] {
			continue
		}
		var eligible bool
		switch policy {
		case PolicyPriority, PolicyRoundRobin:
			eligible = true
		case PolicyRuntimeQueue:
			load := loads[candidate]
			eligible = load.Waiting < bestWaiting || (load.Waiting == bestWaiting &&
				(load.Running < bestRunning || (load.Running == bestRunning && g.active[candidate] < best)))
			if eligible {
				bestWaiting, bestRunning = load.Waiting, load.Running
			}
		case PolicyPrefixAffinity:
			// Rendezvous hashing keeps a prompt prefix on the same target
			// across gateway replicas while targets stay ready.
			framed, _ := json.Marshal([]string{group, clientID, string(prefix), candidate})
			hash := sha256.Sum256(framed)
			eligible = chosen == "" || bytes.Compare(hash[:], bestHash[:]) > 0
			if eligible {
				bestHash = hash
			}
		default: // least-inflight
			eligible = g.active[candidate] < best
		}
		if !eligible {
			continue
		}
		chosen, chosenIndex, best = candidate, idx, g.active[candidate]
		if policy == PolicyPriority || policy == PolicyRoundRobin {
			break
		}
	}
	if chosen == "" {
		return "", "", errNoTargets
	}
	g.active[chosen]++
	if g.selections[group] == nil {
		g.selections[group] = map[string]uint64{}
	}
	g.selections[group][chosen]++
	g.nextIndex[group] = (chosenIndex + 1) % len(targets)
	return chosen, signal, nil
}

func (g *Gateway) release(target string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active[target]--
	if g.active[target] <= 0 {
		delete(g.active, target)
	}
}

func anyReady(targets []string, ready map[string]bool) bool {
	for _, id := range targets {
		if ready[id] {
			return true
		}
	}
	return false
}
