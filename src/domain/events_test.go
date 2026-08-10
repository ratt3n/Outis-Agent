package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMemoryEventStoreAssignsIncreasingSequences(t *testing.T) {
	store := NewMemoryEventStore()
	first, err := store.Append(Event{RunID: "run-1", Kind: EventRunCreated, Message: "created"})
	if err != nil {
		t.Fatalf("append first: %v", err)
	}
	second, err := store.Append(Event{RunID: "run-1", Kind: EventToolCall, Message: "http_request"})
	if err != nil {
		t.Fatalf("append second: %v", err)
	}
	if first.Sequence != 1 || second.Sequence != 2 {
		t.Fatalf("sequences = %d, %d; want 1, 2", first.Sequence, second.Sequence)
	}
	if first.Timestamp.IsZero() || second.Timestamp.IsZero() {
		t.Fatal("event timestamps were not assigned")
	}

	events := store.Events()
	if len(events) != 2 {
		t.Fatalf("Events() length = %d, want 2", len(events))
	}
	if !events[0].Timestamp.Before(time.Now().Add(time.Second)) {
		t.Fatal("first timestamp is unexpectedly in the future")
	}
}

func TestMemoryEventStoreCopiesEventData(t *testing.T) {
	store := NewMemoryEventStore()
	data := map[string]any{"status": "observed"}
	if _, err := store.Append(Event{RunID: "run-1", Kind: EventCandidate, Data: data}); err != nil {
		t.Fatalf("append: %v", err)
	}
	data["status"] = "confirmed"
	if got := store.Events()[0].Data["status"]; got != "observed" {
		t.Fatalf("stored event data changed through caller map: %v", got)
	}
}

func TestMemoryEventStoreFiltersEventsByRun(t *testing.T) {
	store := NewMemoryEventStore()
	for _, event := range []Event{
		{RunID: "run-1", Kind: EventRunCreated},
		{RunID: "run-2", Kind: EventRunCreated},
		{RunID: "run-1", Kind: EventMessage},
	} {
		if _, err := store.Append(event); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	got := store.EventsForRun("run-1")
	if len(got) != 2 || got[0].RunID != "run-1" || got[1].RunID != "run-1" {
		t.Fatalf("EventsForRun(run-1) = %#v", got)
	}
}

func TestEventJSONUsesStableWireFieldNames(t *testing.T) {
	data, err := json.Marshal(Event{Sequence: 7, RunID: "run-1", Kind: EventMessage, Message: "hello"})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	text := string(data)
	for _, field := range []string{"\"sequence\"", "\"run_id\"", "\"kind\"", "\"message\""} {
		if !strings.Contains(text, field) {
			t.Fatalf("wire event missing %s: %s", field, text)
		}
	}
	if strings.Contains(text, "\"Sequence\"") || strings.Contains(text, "\"RunID\"") {
		t.Fatalf("wire event exposed Go field names: %s", text)
	}
}
