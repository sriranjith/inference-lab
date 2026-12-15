// Package config embeds the kustomize tree used by the local launcher. The
// same tree is applied directly with `kubectl apply -k config/default`.
package config

import "embed"

// Kustomize holds the installation overlays and their bases.
//
//go:embed default crd rbac manager platform storage network-policy
var Kustomize embed.FS

// DefaultOverlay is the overlay that installs the complete lab.
const DefaultOverlay = "default"
