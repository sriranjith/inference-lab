// Package validation holds the identifier and quantity rules shared by the
// platform API, gateway and preparer. They mirror the CRD schema patterns.
package validation

import (
	"regexp"
	"strings"
)

// Length limits enforced by the platform API.
const (
	MaxModelIDLength = 50
	MaxRevisionLen   = 128
)

var (
	// modelID is a DNS-1123 label; it doubles as the Kubernetes object name.
	modelID       = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	openAIModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	repository    = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	revision      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	ggufFilename  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.gguf$`)
	commitSHA     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	cpu           = regexp.MustCompile(`^([1-9][0-9]*m|[1-9][0-9]*)$`)
	memory        = regexp.MustCompile(`^[1-9][0-9]*(Mi|Gi)$`)
)

// IsName reports whether s is a DNS-1123 label (without a length limit).
func IsName(s string) bool { return modelID.MatchString(s) }

// IsModelID reports whether s is a valid platform model ID.
func IsModelID(s string) bool { return len(s) <= MaxModelIDLength && modelID.MatchString(s) }

// IsOpenAIModelID reports whether s is a valid upstream OpenAI model ID.
func IsOpenAIModelID(s string) bool { return openAIModelID.MatchString(s) }

// IsRepository reports whether s is a Hugging Face owner/name repository.
// Dot-only segments are rejected so the value cannot traverse URL paths.
func IsRepository(s string) bool {
	if !repository.MatchString(s) {
		return false
	}
	owner, name, _ := strings.Cut(s, "/")
	return strings.Trim(owner, ".") != "" && strings.Trim(name, ".") != ""
}

// IsRevision reports whether s is a safe branch, tag or commit reference.
// Artifact IDs use the same rule.
func IsRevision(s string) bool { return revision.MatchString(s) }

// IsGGUFFilename reports whether s is a safe top-level GGUF filename.
func IsGGUFFilename(s string) bool { return ggufFilename.MatchString(s) }

// IsCommitSHA reports whether s is a full lowercase hexadecimal Git SHA-1.
func IsCommitSHA(s string) bool { return commitSHA.MatchString(s) }

// IsCPU reports whether s is a positive CPU quantity such as 1 or 500m.
func IsCPU(s string) bool { return cpu.MatchString(s) }

// IsMemory reports whether s is a positive memory quantity in Mi or Gi.
func IsMemory(s string) bool { return memory.MatchString(s) }
