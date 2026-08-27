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

// ParseIdentity 将外部输入限制为匿名、account_a 或 account_b，避免创建未配置 profile 的 Run。
func ParseIdentity(value string) (Identity, error) {
	identity := Identity(strings.TrimSpace(value))
	switch identity {
	case IdentityAnonymous, IdentityAccountA, IdentityAccountB:
		return identity, nil
	default:
		return "", fmt.Errorf("unknown identity %q", value)
	}
}

// Valid 判断身份是否属于当前版本明确支持的三种隔离 profile。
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

// TransitionRun 校验 Run 的生命周期跃迁，拒绝从终态或未启动状态直接跳到其他状态。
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

// Validate 校验 Run 的公开标识、精确目标、身份和内层 Turn 状态，防止无效状态进入控制面。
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

// TransitionTurn 校验 Turn 的运行、中断和终态跃迁，保证认证暂停可以恢复但不能绕过终态。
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

// Valid 判断候选结果状态是否在最简报告契约允许的集合内。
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

// AuthRequest 可安全暴露给模型和 UI；结构中不包含凭据原文，秘密必须通过控制面提交。
type AuthRequest struct {
	Kind     string       `json:"kind"`
	URL      string       `json:"url,omitempty"`
	Identity Identity     `json:"identity"`
	Message  string       `json:"message"`
	Methods  []AuthMethod `json:"methods"`
}

// AuthResume 是控制面返回给暂停工具的唯一载荷；它只携带不透明凭据引用，并区分手动与自动登录。
type AuthResume struct {
	CredentialRef string `json:"credential_ref,omitempty"`
	ManualLogin   bool   `json:"manual_login,omitempty"`
}
