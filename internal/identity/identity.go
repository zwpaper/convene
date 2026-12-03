package identity

import (
	"context"

	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

// Caller represents the resolved 1D identity (Principal + Actor) for a request.
type Caller struct {
	Principal sqlcgen.Principal `json:"principal"`
	Actor     sqlcgen.Actor     `json:"actor"`
}

type callerContextKey struct{}

// WithCaller stores Caller in ctx.
func WithCaller(ctx context.Context, caller Caller) context.Context {
	return context.WithValue(ctx, callerContextKey{}, caller)
}

// FromContext retrieves Caller from ctx.
func FromContext(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerContextKey{}).(Caller)
	return c, ok
}
