package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A runbook is a plan written down once and carried out step by step: an
// ordered list of the act operations the hub already offers, each naming what
// it acts on. It is what an AI operator proposes and a person allows.
//
// The vocabulary is closed, exactly as [CommandKind] is. A step names one of
// the operations below and nothing else, and each one carries the targets that
// operation needs — never a command, never an argument that reaches a shell.
// Adding a kind here is adding it to the Service method that carries it out;
// there is no step that means "whatever this string says".

// RunbookStepKind names one act operation a step performs.
type RunbookStepKind string

const (
	StepRestartUnit         RunbookStepKind = "restart_unit"
	StepStartUnit           RunbookStepKind = "start_unit"
	StepStopUnit            RunbookStepKind = "stop_unit"
	StepEnableUnit          RunbookStepKind = "enable_unit"
	StepDisableUnit         RunbookStepKind = "disable_unit"
	StepRestartContainer    RunbookStepKind = "restart_container"
	StepStartContainer      RunbookStepKind = "start_container"
	StepStopContainer       RunbookStepKind = "stop_container"
	StepRunCleanup          RunbookStepKind = "run_cleanup"
	StepDeployApplication   RunbookStepKind = "deploy_application"
	StepRollbackApplication RunbookStepKind = "rollback_application"
	StepRunApplicationTask  RunbookStepKind = "run_application_task"
	StepUpdateAgent         RunbookStepKind = "update_agent"
)

// RunbookStepKinds is every kind a step may name, in the order a listing and
// an error message spell them.
var RunbookStepKinds = []RunbookStepKind{
	StepRestartUnit, StepStartUnit, StepStopUnit, StepEnableUnit, StepDisableUnit,
	StepRestartContainer, StepStartContainer, StepStopContainer, StepRunCleanup, StepDeployApplication,
	StepRollbackApplication, StepRunApplicationTask, StepUpdateAgent,
}

// RunbookStep is one operation of a runbook: which kind, what it acts on, and
// whether a person has to allow the run before it happens.
//
// The target fields are a union: each kind reads the ones it needs and
// [RunbookStep.Validate] refuses a step that left one of them out. A field a
// kind does not use is absent from the JSON rather than empty in it.
type RunbookStep struct {
	Kind RunbookStepKind `json:"kind"`
	// Host is the host's id or the name it was added with, for the three
	// kinds that act on one.
	Host string `json:"host,omitempty"`
	// Unit and Container are what the unit and container steps act on; both
	// are refused by ValidName before they reach a host.
	Unit      string `json:"unit,omitempty"`
	Container string `json:"container,omitempty"`
	// Kinds is what run_cleanup prunes: "all", or any of images,
	// containers, volumes and build-cache.
	Kinds []PruneKind `json:"kinds,omitempty"`
	// Application is the application's id, for the three kinds that act on
	// one, and Task is one of its tasks by id or name.
	Application string `json:"application,omitempty"`
	Task        string `json:"task,omitempty"`
	// To is the deployment a rollback puts back; empty means the
	// application's previous succeeded one.
	To string `json:"to,omitempty"`
	// Version is the release update_agent asks a host's agent to move to.
	Version string `json:"version,omitempty"`
	// NeedsApproval is true unless a step says otherwise, which is what
	// UnmarshalJSON below is for: a plan that forgot to mention approval
	// asks for it.
	NeedsApproval bool `json:"needs_approval"`
}

// UnmarshalJSON decodes a step, defaulting NeedsApproval to true when the key
// is absent. Go's zero value for a bool is false, and a step whose author
// never mentioned approval must not be the one step that runs unattended;
// "needs_approval": false is how a caller says otherwise, deliberately.
func (s *RunbookStep) UnmarshalJSON(data []byte) error {
	type plain RunbookStep // no UnmarshalJSON of its own, so this does not recurse
	step := plain{NeedsApproval: true}
	if err := json.Unmarshal(data, &step); err != nil {
		return err
	}
	*s = RunbookStep(step)
	return nil
}

// Runbook is a named plan belonging to one organization.
type Runbook struct {
	ID          string        `json:"id"` // eight hex characters
	OrgID       string        `json:"org_id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Steps       []RunbookStep `json:"steps"`
	CreatedBy   string        `json:"created_by"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

// RunStatus is where one run of a runbook has got to.
type RunStatus string

const (
	// RunPendingApproval is a run waiting for a person. It is also the
	// queue: a run a person has approved stays here, carrying who approved
	// it, until the hub that owns the command channel claims it.
	RunPendingApproval RunStatus = "pending_approval"
	RunRunning         RunStatus = "running"
	RunSucceeded       RunStatus = "succeeded"
	RunFailed          RunStatus = "failed"
	RunRejected        RunStatus = "rejected"
)

// RunbookStepResult is what one executed step left behind.
type RunbookStepResult struct {
	Step       RunbookStep `json:"step"`
	OK         bool        `json:"ok"`
	Output     string      `json:"output"`
	FinishedAt time.Time   `json:"finished_at"`
}

// RunbookRun is one execution of a runbook: who asked, who allowed it, how
// far it got, and what each step it ran had to say.
type RunbookRun struct {
	ID        string    `json:"id"` // eight hex characters
	OrgID     string    `json:"org_id"`
	RunbookID string    `json:"runbook_id"`
	Status    RunStatus `json:"status"`
	// RequestedBy is whoever asked for the run — a token's name, a user's
	// email — and ApprovedBy is the person who allowed it, empty while
	// nobody has.
	RequestedBy string `json:"requested_by"`
	ApprovedBy  string `json:"approved_by"`
	// CurrentStep is how many steps have finished, so a run that stopped
	// says where.
	CurrentStep int                 `json:"current_step"`
	Results     []RunbookStepResult `json:"results"`
	CreatedAt   time.Time           `json:"created_at"`
	StartedAt   time.Time           `json:"started_at"`  // the zero time until it is claimed
	FinishedAt  time.Time           `json:"finished_at"` // the zero time until it ends
}

// ErrInvalidRunbook is what every refusal below wraps, so an API handler
// answers 400 for the whole family with one errors.Is.
var ErrInvalidRunbook = errors.New("invalid runbook")

// maxRunbookSteps bounds a plan at the point where it has stopped being a
// runbook and started being a program.
const maxRunbookSteps = 32

// Validate reports the first thing wrong with a runbook, or nil.
func (r Runbook) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("%w: a runbook needs a name", ErrInvalidRunbook)
	}
	if !ValidName(r.Name) {
		return fmt.Errorf("%w: %q is not a runbook name", ErrInvalidRunbook, r.Name)
	}
	if len(r.Steps) == 0 {
		return fmt.Errorf("%w: a runbook needs at least one step", ErrInvalidRunbook)
	}
	if len(r.Steps) > maxRunbookSteps {
		return fmt.Errorf("%w: a runbook takes at most %d steps", ErrInvalidRunbook, maxRunbookSteps)
	}
	for i, step := range r.Steps {
		if err := step.Validate(); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

// NeedsApproval reports whether any step of the runbook asks for a person,
// which is what makes a run of it wait for one.
func (r Runbook) NeedsApproval() bool {
	for _, step := range r.Steps {
		if step.NeedsApproval {
			return true
		}
	}
	return false
}

// Validate reports the first thing wrong with a step, or nil. An unknown kind
// is refused here and nowhere else: this is the whole vocabulary, and a step
// that named something outside it never reaches a host to be sanitised there.
func (s RunbookStep) Validate() error {
	switch s.Kind {
	case StepRestartUnit, StepStartUnit, StepStopUnit, StepEnableUnit, StepDisableUnit:
		if err := s.requireHost(); err != nil {
			return err
		}
		return s.requireName("unit", s.Unit)
	case StepRestartContainer, StepStartContainer, StepStopContainer:
		if err := s.requireHost(); err != nil {
			return err
		}
		return s.requireName("container", s.Container)
	case StepRunCleanup:
		if err := s.requireHost(); err != nil {
			return err
		}
		if len(s.Kinds) == 0 {
			return fmt.Errorf("%w: run_cleanup needs at least one kind", ErrInvalidRunbook)
		}
		for _, kind := range s.Kinds {
			if !kind.Valid() {
				return fmt.Errorf("%w: %q is not a cleanup kind", ErrInvalidRunbook, kind)
			}
		}
		return nil
	case StepDeployApplication:
		return s.requireApplication()
	case StepRollbackApplication:
		return s.requireApplication()
	case StepRunApplicationTask:
		if err := s.requireApplication(); err != nil {
			return err
		}
		if strings.TrimSpace(s.Task) == "" {
			return fmt.Errorf("%w: run_application_task needs a task", ErrInvalidRunbook)
		}
		return nil
	case StepUpdateAgent:
		if err := s.requireHost(); err != nil {
			return err
		}
		if !ValidVersion(s.Version) {
			return fmt.Errorf("%w: %q is not a version", ErrInvalidRunbook, s.Version)
		}
		return nil
	}
	return fmt.Errorf("%w: %q is not a step kind: one of %s", ErrInvalidRunbook, s.Kind, stepKindList())
}

// requireHost, requireName and requireApplication are the three refusals the
// switch above shares, so a missing target reads the same sentence whichever
// kind left it out.
func (s RunbookStep) requireHost() error {
	if strings.TrimSpace(s.Host) == "" {
		return fmt.Errorf("%w: %s needs a host", ErrInvalidRunbook, s.Kind)
	}
	return nil
}

func (s RunbookStep) requireName(what, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: %s needs a %s", ErrInvalidRunbook, s.Kind, what)
	}
	if !ValidName(value) {
		return fmt.Errorf("%w: %q is not a %s name", ErrInvalidRunbook, value, what)
	}
	return nil
}

func (s RunbookStep) requireApplication() error {
	if strings.TrimSpace(s.Application) == "" {
		return fmt.Errorf("%w: %s needs an application", ErrInvalidRunbook, s.Kind)
	}
	return nil
}

// Describe renders a step as one line, for an event message, a listing and
// the dashboard alike.
func (s RunbookStep) Describe() string {
	switch s.Kind {
	case StepRestartUnit, StepStartUnit, StepStopUnit, StepEnableUnit, StepDisableUnit:
		return fmt.Sprintf("%s %s on %s", s.Kind, s.Unit, s.Host)
	case StepRestartContainer, StepStartContainer, StepStopContainer:
		return fmt.Sprintf("%s %s on %s", s.Kind, s.Container, s.Host)
	case StepRunCleanup:
		return fmt.Sprintf("run_cleanup %s on %s", joinPruneKinds(s.Kinds), s.Host)
	case StepDeployApplication:
		return fmt.Sprintf("deploy_application %s", s.Application)
	case StepRollbackApplication:
		if s.To != "" {
			return fmt.Sprintf("rollback_application %s to %s", s.Application, s.To)
		}
		return fmt.Sprintf("rollback_application %s", s.Application)
	case StepRunApplicationTask:
		return fmt.Sprintf("run_application_task %s of %s", s.Task, s.Application)
	case StepUpdateAgent:
		return fmt.Sprintf("update_agent %s to %s", s.Host, s.Version)
	}
	return string(s.Kind)
}

// joinPruneKinds renders a cleanup step's kinds for Describe.
func joinPruneKinds(kinds []PruneKind) string {
	parts := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		parts = append(parts, string(kind))
	}
	return strings.Join(parts, ",")
}

// stepKindList names every kind, for the refusal an unknown one gets.
func stepKindList() string {
	parts := make([]string, 0, len(RunbookStepKinds))
	for _, kind := range RunbookStepKinds {
		parts = append(parts, string(kind))
	}
	return strings.Join(parts, ", ")
}
