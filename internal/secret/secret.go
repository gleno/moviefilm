package secret

import (
	"context"

	"github.com/gleno/fault"
)

var Missing = fault.Sentinel("missing secret")

type Source interface {
	ReadSecret(ctx context.Context, name string) (string, error)
}
