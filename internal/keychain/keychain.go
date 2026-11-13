package keychain

import (
	"context"
	"os/exec"
	"strings"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/secret"
)

type _Keychain struct{}

func New() secret.Source { return _Keychain{} }

func (_Keychain) ReadSecret(ctx context.Context, name string) (string, error) {
	found, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", name, "-w").Output()
	if err != nil {
		return "", fault.From(secret.Missing, "the keychain holds no item named "+name)
	}
	return strings.TrimSpace(string(found)), nil
}
