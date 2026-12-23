package daemon

import (
	"fmt"
	"sync"
)

// ApiError is the shared error shape mapped to HTTP responses.
type ApiError struct {
	Status  int
	Code    string
	Message string
	Details any
}

func NewApiError(status int, code, message string, details any) *ApiError {
	return &ApiError{Status: status, Code: code, Message: message, Details: details}
}

func (e *ApiError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func apiErrorBody(err *ApiError) map[string]any {
	body := map[string]any{
		"error": err.Message,
		"code":  err.Code,
	}
	if err.Details != nil {
		body["details"] = err.Details
	}
	return body
}

// EventHub is the in-process fan-out from the session manager to /api/ws clients.
type EventHub struct {
	mu        sync.RWMutex
	nextID    int
	listeners map[int]func(HostEvent)
}

func NewEventHub() *EventHub {
	return &EventHub{listeners: map[int]func(HostEvent){}}
}

func (h *EventHub) Subscribe(listener func(HostEvent)) func() {
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	if h.listeners == nil {
		h.listeners = map[int]func(HostEvent){}
	}
	h.listeners[id] = listener
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.listeners, id)
		h.mu.Unlock()
	}
}

func (h *EventHub) Publish(message HostEvent) {
	h.mu.RLock()
	listeners := make([]func(HostEvent), 0, len(h.listeners))
	for _, fn := range h.listeners {
		listeners = append(listeners, fn)
	}
	h.mu.RUnlock()
	for _, fn := range listeners {
		func() {
			defer func() { _ = recover() }()
			fn(message)
		}()
	}
}

func (h *EventHub) Size() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.listeners)
}

func errorMessage(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func asIntPointer(v int) *int { return &v }

func asFloatPointer(v float64) *float64 { return &v }

func asInt64Pointer(v int64) *int64 { return &v }

func strPtrValue[T any](p *T) string {
	if p == nil {
		return ""
	}
	return fmt.Sprint(*p)
}
