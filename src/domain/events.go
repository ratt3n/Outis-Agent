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

// NewMemoryEventStore 创建进程内事件存储；它用于实时 UI 和测试，不承担跨进程持久化。
func NewMemoryEventStore() *MemoryEventStore {
	return &MemoryEventStore{}
}

// Append 为事件分配单调序列号并复制可变数据，确保订阅者不能修改存储中的历史记录。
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

// Events 返回事件及其顶层数据映射的副本，调用方可安全遍历而不会持有存储锁。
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

// EventsForRun 按 Run ID 筛选事件，用于报告生成和 SSE 重放；空 ID 返回空结果。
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

// cloneEvent 复制事件及其数据映射，避免把内部可变引用暴露给调用方。
func cloneEvent(event Event) Event {
	event.Data = cloneData(event.Data)
	return event
}

// cloneData 复制事件数据的顶层映射；嵌套值由写入方负责保持不可变语义。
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
