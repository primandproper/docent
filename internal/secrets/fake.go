package secrets

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

var errEmpty = errors.New("an empty secret can't be stored")

// Memory is an in-memory Store for tests.
type Memory struct {
	_      struct{}
	Stored map[string]string
	// Err, when set, is what every call fails with: a store that can't be reached.
	Err error
	mu  sync.Mutex
}

var _ Store = (*Memory)(nil)

// GetSecret implements Store.
func (m *Memory) GetSecret(_ context.Context, name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.Err != nil {
		return "", m.Err
	}

	secret, ok := m.Stored[name]
	if !ok {
		return "", fmt.Errorf("%q: %w", name, ErrNotFound)
	}

	return secret, nil
}

// SetSecret implements Store. Like the real store, it refuses an empty secret.
func (m *Memory) SetSecret(_ context.Context, name, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.Err != nil {
		return m.Err
	}

	if secret == "" {
		return errEmpty
	}

	if m.Stored == nil {
		m.Stored = map[string]string{}
	}

	m.Stored[name] = secret

	return nil
}

// DeleteSecret implements Store.
func (m *Memory) DeleteSecret(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.Err != nil {
		return m.Err
	}

	if _, ok := m.Stored[name]; !ok {
		return fmt.Errorf("%q: %w", name, ErrNotFound)
	}

	delete(m.Stored, name)

	return nil
}

// Close implements Store. There is nothing to close.
func (m *Memory) Close() error { return nil }
