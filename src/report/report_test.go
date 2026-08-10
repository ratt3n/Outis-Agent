package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ratt3n/Outis-Agent/src/domain"
)

func TestWriteMarkdownContainsMinimalCandidateEvidenceWithoutSecrets(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	run := domain.Run{
		ID:        "run-1",
		Scope:     scope,
		Identity:  domain.IdentityAccountA,
		State:     domain.RunCompleted,
		CreatedAt: time.Date(2026, 8, 9, 1, 2, 3, 0, time.UTC),
		UpdatedAt: time.Date(2026, 8, 9, 1, 3, 4, 0, time.UTC),
		Turn:      domain.Turn{ID: "turn-1", State: domain.TurnCompleted},
		Candidate: domain.CandidateResult{
			Status:      domain.Candidate,
			Title:       "Reflected input",
			Summary:     "A bounded observation was recorded for manual review.",
			EvidenceIDs: []string{"event-3"},
			Observation: []string{"response reflected the marker"},
		},
	}
	events := []domain.Event{{
		Sequence:  3,
		RunID:     run.ID,
		TurnID:    run.Turn.ID,
		Identity:  run.Identity,
		Kind:      domain.EventToolResult,
		Message:   "bounded response",
		Timestamp: run.UpdatedAt,
		Data:      map[string]any{"evidence_id": "event-3"},
	}}
	path := filepath.Join(t.TempDir(), "report.md")
	if err := WriteMarkdown(path, Document{Run: run, Events: events}); err != nil {
		t.Fatalf("WriteMarkdown: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	text := string(data)
	for _, want := range []string{"app.example.com", "account_a", "candidate", "Reflected input", "event-3"} {
		if !strings.Contains(text, want) {
			t.Errorf("report missing %q: %s", want, text)
		}
	}
	for _, secret := range []string{"password-that-must-not-leak", "session=must-not-leak"} {
		if strings.Contains(text, secret) {
			t.Errorf("report contains secret %q", secret)
		}
	}
}
