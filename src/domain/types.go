package domain

import (
	"fmt"
	"strings"
	"time"
)

type Identity string

const (
	IdentityAnonymous Identity = "anonymous"
	IdentityAccountA  Identity = "account_a"
	IdentityAccountB  Identity = "account_b"
)

func ParseIdentity(value string) (Identity, error) {
	identity := Identity(strings.TrimSpace(value))
	switch identity {
	case IdentityAnonymous, IdentityAccountA, IdentityAccountB:
		return identity, nil
	default:
		return "", fmt.Errorf("unknown identity %q", value)
	}
}

func (i Identity) Valid() bool {
	_, err := ParseIdentity(string(i))
	return err == nil
}

type RunState string

const (
	RunCreated   RunState = "created"
	RunActive    RunState = "active"
	RunCompleted RunState = "completed"
	RunFailed    RunState = "failed"
	RunCanceled  RunState = "canceled"
)

func TransitionRun(from, to RunState) error {
	valid := false
	switch from {
	case RunCreated:
		valid = to == RunActive
	case RunActive:
		valid = to == RunCompleted || to == RunFailed || to == RunCanceled
	}
	if !valid {
		return fmt.Errorf("invalid run transition %s -> %s", from, to)
	}
	return nil
}

type Run struct {
	ID            string          `json:"id"`
	Scope         Scope           `json:"scope"`
	Identity      Identity        `json:"identity"`
	State         RunState        `json:"state"`
	Turn          Turn            `json:"turn"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	Candidate     CandidateResult `json:"candidate"`
	CredentialRef string          `json:"-"`
	CheckpointID  string          `json:"-"`
}

func (r Run) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("run id is required")
	}
	if !r.Identity.Valid() {
		return fmt.Errorf("invalid run identity %q", r.Identity)
	}
	if strings.TrimSpace(r.Scope.TargetHost) == "" {
		return fmt.Errorf("run scope target host is required")
	}
	switch r.State {
	case RunCreated, RunActive, RunCompleted, RunFailed, RunCanceled:
	default:
		return fmt.Errorf("invalid run state %q", r.State)
	}
	if strings.TrimSpace(r.Turn.ID) == "" {
		return fmt.Errorf("turn id is required")
	}
	switch r.Turn.State {
	case TurnIdle, TurnRunning, TurnWaitingAuth, TurnWaitingUser, TurnCompleted, TurnFailed, TurnCanceled:
	default:
		return fmt.Errorf("invalid turn state %q", r.Turn.State)
	}
	return nil
}

type TurnState string

type Turn struct {
	ID        string    `json:"id"`
	State     TurnState `json:"state"`
	StartedAt time.Time `json:"started_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

const (
	TurnIdle        TurnState = "idle"
	TurnRunning     TurnState = "running"
	TurnWaitingAuth TurnState = "waiting_auth"
	TurnWaitingUser TurnState = "waiting_user"
	TurnCompleted   TurnState = "completed"
	TurnFailed      TurnState = "failed"
	TurnCanceled    TurnState = "canceled"
)

func TransitionTurn(from, to TurnState) error {
	valid := false
	switch from {
	case TurnIdle:
		valid = to == TurnRunning
	case TurnRunning:
		valid = to == TurnIdle || to == TurnWaitingAuth || to == TurnWaitingUser ||
			to == TurnCompleted || to == TurnFailed || to == TurnCanceled
	case TurnWaitingAuth, TurnWaitingUser:
		valid = to == TurnRunning || to == TurnCanceled
	}
	if !valid {
		return fmt.Errorf("invalid turn transition %s -> %s", from, to)
	}
	return nil
}

type CandidateStatus string

const (
	CandidateObserved       CandidateStatus = "observed"
	Candidate               CandidateStatus = "candidate"
	CandidateAwaitingReview CandidateStatus = "awaiting_review"
	CandidateConfirmed      CandidateStatus = "confirmed"
	CandidateRejected       CandidateStatus = "rejected"
	CandidateOutOfScope     CandidateStatus = "out_of_scope"
)

func (s CandidateStatus) Valid() bool {
	switch s {
	case CandidateObserved, Candidate, CandidateAwaitingReview, CandidateConfirmed, CandidateRejected, CandidateOutOfScope:
		return true
	default:
		return false
	}
}

type CandidateResult struct {
	Status      CandidateStatus `json:"status,omitempty"`
	Title       string          `json:"title,omitempty"`
	Summary     string          `json:"summary,omitempty"`
	EvidenceIDs []string        `json:"evidence_ids,omitempty"`
	Observation []string        `json:"observations,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at,omitempty"`
}

type AuthMethod string

const (
	AuthMethodPassword AuthMethod = "password"
	AuthMethodCookie   AuthMethod = "cookie"
	AuthMethodManual   AuthMethod = "manual_login"
)

// AuthRequest is safe to expose to the model and UI. It deliberately contains
// no credential material; secrets are submitted through the control plane.
type AuthRequest struct {
	Kind     string       `json:"kind"`
	URL      string       `json:"url,omitempty"`
	Identity Identity     `json:"identity"`
	Message  string       `json:"message"`
	Methods  []AuthMethod `json:"methods"`
}

// AuthResume is the only value the control plane sends back to a paused tool.
// It carries an opaque credential reference, never the credential itself, and
// distinguishes manual browser login from an automatic credential login.
type AuthResume struct {
	CredentialRef string `json:"credential_ref,omitempty"`
	ManualLogin   bool   `json:"manual_login,omitempty"`
}
