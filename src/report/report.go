package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ratt3n/Outis-Agent/src/domain"
)

type Document struct {
	Run         domain.Run     `json:"run"`
	Events      []domain.Event `json:"events"`
	GeneratedAt time.Time      `json:"generated_at"`
}

func NewDocument(run domain.Run, events []domain.Event) Document {
	if run.UpdatedAt.IsZero() {
		run.UpdatedAt = time.Now().UTC()
	}
	return Document{
		Run:         run,
		Events:      append([]domain.Event(nil), events...),
		GeneratedAt: time.Now().UTC(),
	}
}

func WriteJSON(path string, document Document) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("report path is required")
	}
	if document.GeneratedAt.IsZero() {
		document.GeneratedAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	if err := writeFile(path, append(data, '\n')); err != nil {
		return err
	}
	return nil
}

func WriteMarkdown(path string, document Document) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("report path is required")
	}
	content := renderMarkdown(document)
	return writeFile(path, []byte(content))
}

func renderMarkdown(document Document) string {
	run := document.Run
	var builder strings.Builder
	builder.WriteString("# Authorized SRC Run Report\n\n")
	fmt.Fprintf(&builder, "- Run: `%s`\n", run.ID)
	fmt.Fprintf(&builder, "- Target: `%s`\n", run.Scope.TargetHost)
	fmt.Fprintf(&builder, "- Identity: `%s`\n", run.Identity)
	fmt.Fprintf(&builder, "- State: `%s`\n", run.State)
	fmt.Fprintf(&builder, "- Turn: `%s`\n", run.Turn.State)
	if !run.CreatedAt.IsZero() {
		fmt.Fprintf(&builder, "- Started: `%s`\n", run.CreatedAt.UTC().Format(time.RFC3339))
	}
	if !run.UpdatedAt.IsZero() {
		fmt.Fprintf(&builder, "- Updated: `%s`\n", run.UpdatedAt.UTC().Format(time.RFC3339))
	}
	builder.WriteString("\n## Candidate\n\n")
	fmt.Fprintf(&builder, "- Status: `%s`\n", run.Candidate.Status)
	if run.Candidate.Title != "" {
		fmt.Fprintf(&builder, "- Title: %s\n", run.Candidate.Title)
	}
	if run.Candidate.Summary != "" {
		fmt.Fprintf(&builder, "- Summary: %s\n", run.Candidate.Summary)
	}
	if len(run.Candidate.Observation) > 0 {
		builder.WriteString("\nObservations:\n")
		for _, observation := range run.Candidate.Observation {
			fmt.Fprintf(&builder, "- %s\n", observation)
		}
	}
	if len(run.Candidate.EvidenceIDs) > 0 {
		builder.WriteString("\nEvidence references:\n")
		for _, evidenceID := range run.Candidate.EvidenceIDs {
			fmt.Fprintf(&builder, "- `%s`\n", evidenceID)
		}
	}
	builder.WriteString("\n## Event summary\n\n")
	for _, event := range document.Events {
		message := strings.TrimSpace(event.Message)
		if len(message) > 240 {
			message = message[:240] + "..."
		}
		fmt.Fprintf(&builder, "- #%d `%s`: %s\n", event.Sequence, event.Kind, message)
	}
	return builder.String()
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".report-*.tmp")
	if err != nil {
		return fmt.Errorf("create report temp file: %w", err)
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set report temp mode: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write report: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close report: %w", err)
	}
	if err := os.Rename(temporaryName, path); err != nil {
		return fmt.Errorf("replace report: %w", err)
	}
	return nil
}
