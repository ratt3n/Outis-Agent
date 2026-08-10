package domain

import "testing"

func TestParseIdentityAcceptsOnlyConfiguredIdentities(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Identity
	}{
		{name: "anonymous", in: "anonymous", want: IdentityAnonymous},
		{name: "account a", in: "account_a", want: IdentityAccountA},
		{name: "account b", in: "account_b", want: IdentityAccountB},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseIdentity(tt.in)
			if err != nil {
				t.Fatalf("ParseIdentity(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("ParseIdentity(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	if _, err := ParseIdentity("account_c"); err == nil {
		t.Fatal("ParseIdentity(account_c) unexpectedly succeeded")
	}
}

func TestRunAndTurnTransitionsRejectInvalidEdges(t *testing.T) {
	if err := TransitionRun(RunCreated, RunActive); err != nil {
		t.Fatalf("created -> active: %v", err)
	}
	if err := TransitionRun(RunActive, RunCompleted); err != nil {
		t.Fatalf("active -> completed: %v", err)
	}
	if err := TransitionRun(RunCreated, RunCompleted); err == nil {
		t.Fatal("created -> completed unexpectedly succeeded")
	}

	if err := TransitionTurn(TurnIdle, TurnRunning); err != nil {
		t.Fatalf("idle -> running: %v", err)
	}
	if err := TransitionTurn(TurnRunning, TurnWaitingAuth); err != nil {
		t.Fatalf("running -> waiting_auth: %v", err)
	}
	if err := TransitionTurn(TurnWaitingAuth, TurnRunning); err != nil {
		t.Fatalf("waiting_auth -> running: %v", err)
	}
	if err := TransitionTurn(TurnWaitingAuth, TurnIdle); err == nil {
		t.Fatal("waiting_auth -> idle unexpectedly succeeded")
	}
}

func TestRunContractKeepsCredentialReferenceOpaque(t *testing.T) {
	scope, err := NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	run := Run{
		ID:            "run-1",
		Scope:         scope,
		Identity:      IdentityAccountA,
		State:         RunCreated,
		Turn:          Turn{ID: "turn-1", State: TurnIdle},
		CredentialRef: "opaque-ref",
	}
	if err := run.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	if run.CredentialRef != "opaque-ref" {
		t.Fatalf("CredentialRef = %q, want opaque-ref", run.CredentialRef)
	}
	if run.Identity != IdentityAccountA || run.Scope.TargetHost != "app.example.com" {
		t.Fatalf("run identity/scope = %q/%q", run.Identity, run.Scope.TargetHost)
	}
}

func TestCandidateStatusAcceptsMinimalLifecycle(t *testing.T) {
	for _, status := range []CandidateStatus{
		CandidateObserved,
		Candidate,
		CandidateAwaitingReview,
		CandidateConfirmed,
		CandidateRejected,
		CandidateOutOfScope,
	} {
		if !status.Valid() {
			t.Errorf("CandidateStatus(%q).Valid() = false", status)
		}
	}
	if CandidateStatus("unknown").Valid() {
		t.Fatal("unknown candidate status unexpectedly valid")
	}
}
