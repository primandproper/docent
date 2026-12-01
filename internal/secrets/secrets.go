// Package secrets keeps an integration's token in the operating system's
// credential store: the Keychain on macOS, the Secret Service on Linux and the
// Credential Manager on Windows. A token never goes in a config file.
//
// The store itself is primitives-go's keyring provider. What is Docent's is
// the name its secrets are filed under, and Resolve: the environment first,
// then the store, and which of them answered.
package secrets

import (
	"context"
	"errors"
	"fmt"

	"github.com/primandproper/primitives-go/v2/observability/logging"
	"github.com/primandproper/primitives-go/v2/observability/tracing"
	psecrets "github.com/primandproper/primitives-go/v2/secrets"
	"github.com/primandproper/primitives-go/v2/secrets/keyring"
)

const (
	// service is the name every Docent secret is filed under.
	service = "docent"

	// The places a secret can come from, as `docent doctor` names them.
	SourceEnvironment = "environment"
	SourceStore       = "credential store"
)

// ErrNotFound is what a store returns for a secret that was never stored.
var ErrNotFound = psecrets.ErrSecretNotFound

// Store is the credential store, read and written. A secret is named after
// the integration it belongs to. GetSecret and DeleteSecret return an error
// matching ErrNotFound for a secret that isn't there.
type Store interface {
	psecrets.SecretSource
	psecrets.SecretWriter
}

var _ Store = (*keyring.SecretSource)(nil)

// NewStore returns the operating system's credential store.
func NewStore(logger logging.Logger, tracerProvider tracing.Provider) (Store, error) {
	store, err := keyring.NewSecretSource(service, keyring.WithLogger(logger), keyring.WithTracerProvider(tracerProvider))
	if err != nil {
		return nil, fmt.Errorf("opening the credential store: %w", err)
	}

	return store, nil
}

// Resolve finds a secret: in the environment variable first, which is the
// override and the answer on a machine with no credential store, then in the
// store. source says which, and is empty when there is none. An error means
// the store couldn't be asked, not that the secret is missing.
func Resolve(ctx context.Context, store Store, getenv func(string) string, envVar, name string) (secret, source string, err error) {
	if getenv != nil {
		if secret = getenv(envVar); secret != "" {
			return secret, SourceEnvironment, nil
		}
	}

	if store == nil {
		return "", "", nil
	}

	secret, err = store.GetSecret(ctx, name)

	switch {
	case errors.Is(err, ErrNotFound):
		return "", "", nil
	case err != nil:
		return "", "", err
	case secret == "":
		return "", "", nil
	}

	return secret, SourceStore, nil
}
