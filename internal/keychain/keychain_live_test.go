//go:build live

package keychain

import (
	"errors"
	"testing"

	"github.com/gleno/moviefilm/internal/secret"
)

func TestTheKeychainGivesAStoredSecret(test *testing.T) {
	stored, err := New().ReadSecret(test.Context(), "elevenlabs-api-key")

	if err != nil || stored == "" {
		test.Errorf("no secret came back: %v", err)
	}
}

func TestTheKeychainHoldsNoSecretUnderAnUnknownName(test *testing.T) {
	_, err := New().ReadSecret(test.Context(), "moviefilm-no-such-secret")

	if !errors.Is(err, secret.Missing) {
		test.Errorf("expected secret.Missing, got %v", err)
	}
}
