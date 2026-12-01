package grafana

import (
	"context"
	"sync"
)

// Memory is an in-memory Provider for tests. What it wasn't given is not found.
type Memory struct {
	_ struct{}
	// Statuses are keyed "kind/uid".
	Statuses map[string]Status
	// Asked records every request, in order.
	Asked []Request
	mu    sync.Mutex
}

var _ Provider = (*Memory)(nil)

// Status implements Provider.
func (m *Memory) Status(_ context.Context, request *Request) Status {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.Asked = append(m.Asked, *request)

	if status, ok := m.Statuses[request.Kind+"/"+request.UID]; ok {
		return status
	}

	return Empty(request.Kind, StateNotFound, "")
}
