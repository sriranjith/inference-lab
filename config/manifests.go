package config

import "embed"

// Manifests contains the Kubernetes resources used by the local launcher.
//
//go:embed artifact.yaml catalog.yaml crd.yaml operator.yaml platform.yaml
var Manifests embed.FS
