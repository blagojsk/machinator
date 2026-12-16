package model

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A preview is a short-lived copy of an application, deployed from a pull request or a branch to one named host and
// removed again. It is an application row of its own in the project's preview environment, and a Preview record says
// what it is a preview of and what state it is in.

// PreviewEnvironment is the name of the environment every preview of a project lives in.
const PreviewEnvironment = "preview"

// PreviewKind says what a preview follows.
type PreviewKind string

const (
	// PreviewPullRequest follows a pull request: it is created and redeployed with the head, and removed when the
	// pull request closes.
	PreviewPullRequest PreviewKind = "pull_request"
	// PreviewBranch is made by hand for a branch and follows nothing by itself.
	PreviewBranch PreviewKind = "branch"
)

// Valid reports whether k is one of the two kinds.
func (k PreviewKind) Valid() bool { return k == PreviewPullRequest || k == PreviewBranch }

// PreviewStatus is where a preview stands.
type PreviewStatus string

const (
	// PreviewActive is a preview that is, or is being brought, up.
	PreviewActive PreviewStatus = "active"
	// PreviewRemoving is a preview whose stack is being taken off its host.
	PreviewRemoving PreviewStatus = "removing"
	// PreviewDismissed is a pull request preview somebody removed by hand; it keeps its row so the poll does not
	// create it again.
	PreviewDismissed PreviewStatus = "dismissed"
	// PreviewExpired is a pull request preview that went unused for too long; its row is kept for the same reason.
	PreviewExpired PreviewStatus = "expired"
)

// Valid reports whether s is one of the four statuses.
func (s PreviewStatus) Valid() bool {
	switch s {
	case PreviewActive, PreviewRemoving, PreviewDismissed, PreviewExpired:
		return true
	}
	return false
}

// Live reports whether the preview still has a stack on its host: active or being removed.
func (s PreviewStatus) Live() bool { return s == PreviewActive || s == PreviewRemoving }

// PreviewRemovalReason is why a preview is being removed.
type PreviewRemovalReason string

const (
	// RemovalNone is the reason of a preview that is not being removed.
	RemovalNone PreviewRemovalReason = ""
	// RemovalClosed is a pull request that closed or merged.
	RemovalClosed PreviewRemovalReason = "closed"
	// RemovalDismissed is a removal somebody asked for.
	RemovalDismissed PreviewRemovalReason = "dismissed"
	// RemovalExpired is a preview past its age limit.
	RemovalExpired PreviewRemovalReason = "expired"
	// RemovalDisabled is previews turned off for the base application.
	RemovalDisabled PreviewRemovalReason = "disabled"
)

// Valid reports whether r is a reason or the empty one.
func (r PreviewRemovalReason) Valid() bool {
	switch r {
	case RemovalNone, RemovalClosed, RemovalDismissed, RemovalExpired, RemovalDisabled:
		return true
	}
	return false
}

// The limits a preview's settings may take.
const (
	// MaxPreviewCount is the most previews one application may be allowed.
	MaxPreviewCount = 20
	// MaxPreviewAgeDays is the longest a preview may go undeployed before it is removed.
	MaxPreviewAgeDays = 90
	// MaxPreviewCPUs is the most cores a preview's cap may name.
	MaxPreviewCPUs = 64.0
	// MinPreviewMemory is the least memory, in bytes, a preview's cap may name.
	MinPreviewMemory = 16 * 1024 * 1024
)

// ErrInvalidPreview is what every refusal of a preview's settings or name wraps, so the API answers 400 for the
// family with one errors.Is.
var ErrInvalidPreview = errors.New("invalid preview")

// PreviewSettings is what turns previews on for one base application and bounds them.
type PreviewSettings struct {
	ApplicationID string `json:"application_id"`
	Enabled       bool   `json:"enabled"`
	// HostID is the one host every preview of the application runs on.
	HostID     string  `json:"host_id"`
	MaxCount   int     `json:"max_count"`
	MaxAgeDays int     `json:"max_age_days"`
	CPUs       float64 `json:"cpus"`
	Memory     uint64  `json:"memory"`
	// PolledAt is when the poll last covered these settings, and PollError why it could not.
	PolledAt  time.Time `json:"polled_at"`
	PollError string    `json:"poll_error"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DefaultPreviewSettings are what an application with no row reads as: disabled, three previews, fourteen days, one
// core and 512 MiB.
func DefaultPreviewSettings() PreviewSettings {
	return PreviewSettings{MaxCount: 3, MaxAgeDays: 14, CPUs: 1, Memory: 512 * 1024 * 1024}
}

// Validate reports the first of the four ranges the settings break, or nil.
func (s PreviewSettings) Validate() error {
	switch {
	case s.MaxCount < 1 || s.MaxCount > MaxPreviewCount:
		return fmt.Errorf("%w: max_count must be between 1 and %d", ErrInvalidPreview, MaxPreviewCount)
	case s.MaxAgeDays < 1 || s.MaxAgeDays > MaxPreviewAgeDays:
		return fmt.Errorf("%w: max_age_days must be between 1 and %d", ErrInvalidPreview, MaxPreviewAgeDays)
	case math.IsNaN(s.CPUs) || s.CPUs <= 0 || s.CPUs > MaxPreviewCPUs:
		return fmt.Errorf("%w: cpus must be above 0 and at most %g", ErrInvalidPreview, MaxPreviewCPUs)
	case s.Memory < MinPreviewMemory:
		return fmt.Errorf("%w: memory must be at least %d bytes", ErrInvalidPreview, MinPreviewMemory)
	}
	return nil
}

// Preview is one preview as the API encodes it.
type Preview struct {
	ID                string `json:"id"` // eight hex characters
	OrgID             string `json:"org_id"`
	ProjectID         string `json:"project_id"`
	BaseApplicationID string `json:"base_application_id"`
	// ApplicationID is the preview's own application, and "" once a kept pull request preview has none.
	ApplicationID string               `json:"application_id"`
	Name          string               `json:"name"`
	Kind          PreviewKind          `json:"kind"`
	Number        int                  `json:"number"`
	Label         string               `json:"label"`
	Ref           string               `json:"ref"`
	Commit        string               `json:"commit"`
	Status        PreviewStatus        `json:"status"`
	RemovalReason PreviewRemovalReason `json:"removal_reason"`
	// URL is the application's primary domain with its scheme, and "" before the first successful deploy.
	URL        string    `json:"url"`
	LastError  string    `json:"last_error"`
	CreatedAt  time.Time `json:"created_at"`
	DeployedAt time.Time `json:"deployed_at"`
	// ExpiresAt is derived and never stored: the last deploy, or the creation before one, plus the age limit.
	ExpiresAt time.Time `json:"expires_at"`

	// The rest is the hub's own bookkeeping and is never encoded.
	Repository string     `json:"-"`
	Attempts   int        `json:"-"`
	ClaimedAt  *time.Time `json:"-"`
	DownedAt   *time.Time `json:"-"`
}

// previewLabelPattern is what a branch preview's label may be: a DNS-label-like word of at most twenty characters.
var previewLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,18}[a-z0-9])?$`)

// previewNumberLikeLabel is a label that would read as a pull request's name.
var previewNumberLikeLabel = regexp.MustCompile(`^pr-[0-9]+$`)

// ValidPreviewLabel reports whether s may name a branch preview. Reject before use; do not sanitise.
func ValidPreviewLabel(s string) bool {
	return previewLabelPattern.MatchString(s) && !previewNumberLikeLabel.MatchString(s)
}

// maxPreviewNumberDigits is how many digits a pull request number may have.
const maxPreviewNumberDigits = 10

// PreviewName is the name of a preview's application: base-pr-<number> for a pull request and base-<label> for a
// branch. It answers an error wrapping ErrInvalidPreview for a number outside 1 to ten digits, a label
// ValidPreviewLabel refuses, and a result that is not a usable compose service name. A branch name never reaches it.
func PreviewName(base string, kind PreviewKind, number int, label string) (string, error) {
	var name string
	switch kind {
	case PreviewPullRequest:
		if number < 1 || len(strconv.Itoa(number)) > maxPreviewNumberDigits {
			return "", fmt.Errorf("%w: %d is not a pull request number", ErrInvalidPreview, number)
		}
		name = base + "-pr-" + strconv.Itoa(number)
	case PreviewBranch:
		if !ValidPreviewLabel(label) {
			return "", fmt.Errorf("%w: %q is not a label", ErrInvalidPreview, label)
		}
		name = base + "-" + label
	default:
		return "", fmt.Errorf("%w: %q is not a preview kind", ErrInvalidPreview, kind)
	}
	if !ValidComposeName(name) {
		return "", fmt.Errorf("%w: %q is not a usable name", ErrInvalidPreview, name)
	}
	return name, nil
}

// PreviewSettingsFor is the runtime settings a preview is created with, taken from its base application's. Every
// published port is dropped, every volume whose source is a path is dropped (a named volume is kept), a generated
// application's own service is renamed to the preview's name, and cpus and memory of every service the settings
// name, and of a generated application's own service, become the smaller of their own value and the cap.
func PreviewSettingsFor(base RuntimeSettings, baseName, previewName string, kind ApplicationKind,
	cpus float64, memory uint64) RuntimeSettings {
	out := RuntimeSettings{Services: make(map[string]ServiceSettings, len(base.Services)+1)}
	generated := kind != KindCompose
	for name, svc := range base.Services {
		copied := svc
		copied.Ports = nil
		copied.Volumes = namedVolumesOnly(svc.Volumes)
		copied.Labels = cloneStrings(svc.Labels)
		copied.Extra = cloneAny(svc.Extra)
		if svc.Healthcheck != nil {
			h := *svc.Healthcheck
			h.Test = append([]string(nil), h.Test...)
			copied.Healthcheck = &h
		}
		if generated && name == baseName {
			name = previewName
		}
		out.Services[name] = capped(copied, cpus, memory)
	}
	if generated {
		if _, ok := out.Services[previewName]; !ok {
			out.Services[previewName] = capped(ServiceSettings{}, cpus, memory)
		}
	}
	return out
}

// namedVolumesOnly keeps the volumes whose source is a volume name, and nothing that names a path.
func namedVolumesOnly(volumes []string) []string {
	var kept []string
	for _, v := range volumes {
		source, _, _ := strings.Cut(v, ":")
		if volumeNamePattern.MatchString(source) {
			kept = append(kept, v)
		}
	}
	return kept
}

// capped lowers a service's cpus and memory to the cap; a value of zero is no limit and takes the cap.
func capped(s ServiceSettings, cpus float64, memory uint64) ServiceSettings {
	if s.CPUs == 0 || s.CPUs > cpus {
		s.CPUs = cpus
	}
	if s.Memory == 0 || s.Memory > memory {
		s.Memory = memory
	}
	return s
}

func cloneStrings(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneAny(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
