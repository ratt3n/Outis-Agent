package domain

import (
	"fmt"
	"sync"
	"time"
)

type EventKind string

const (
	EventRunCreated EventKind = "run.created"
	EventRunState   EventKind = "run.state"
	EventTurnState  EventKind = "turn.state"
	EventMessage    EventKind = "message"
	EventToolCall   EventKind = "tool.call"
	EventToolResult EventKind = "tool.result"
	EventAuth       EventKind = "auth.required"
	EventAuthSaved  EventKind = "auth.saved"
	EventError      EventKind = "error"
	EventCandidate  EventKind = "candidate"
	EventReport     EventKind = "report"
)

type Event struct {
	Sequence  uint64         `json:"sequence"`
	Timestamp time.Time      `json:"timestamp"`
	RunID     string         `json:"run_id"`
	TurnID    string         `json:"turn_id,omitempty"`
	Identity  Identity       `json:"identity,omitempty"`
	Kind      EventKind      `json:"kind"`
	Message   string         `json:"message,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

type EventSink interface {
	Append(Event) (Event, error)
}

type MemoryEventStore struct {
	mu     sync.Mutex
	next   uint64
	events []Event
}

func NewMemoryEventStore() *MemoryEventStore {
	return &MemoryEventStore{}
}

func (s *MemoryEventStore) Append(event Event) (Event, error) {
	if s == nil {
		return Event{}, fmt.Errorf("event store is nil")
	}
	if event.RunID == "" {
		return Event{}, fmt.Errorf("event run_id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	event.Sequence = s.next
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	}
	event.Data = cloneData(event.Data)
	s.events = append(s.events, event)
	return cloneEvent(event), nil
}

func (s *MemoryEventStore) Events() []Event {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	events := make([]Event, len(s.events))
	for i, event := range s.events {
		events[i] = cloneEvent(event)
	}
	return events
}

func (s *MemoryEventStore) EventsForRun(runID string) []Event {
	if s == nil || runID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var events []Event
	for _, event := range s.events {
		if event.RunID == runID {
			events = append(events, cloneEvent(event))
		}
	}
	return events
}

func cloneEvent(event Event) Event {
	event.Data = cloneData(event.Data)
	return event
}

func cloneData(data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	copyData := make(map[string]any, len(data))
	for key, value := range data {
		copyData[key] = value
	}
	return copyData
}
