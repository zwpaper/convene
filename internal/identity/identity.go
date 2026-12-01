package identity

import (
	"context"
	"errors"
	"fmt"
	"unicode"

	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

const maxProfileLength = 64

// Caller represents the authenticated 2D identity (Principal + Actor) for a request.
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

// ValidateProfile checks that an X-Actor-Profile header value is safe and bounded.
func ValidateProfile(profile string) error {
	if profile == "" {
		return errors.New("profile must not be empty")
	}
	if len(profile) > maxProfileLength {
		return fmt.Errorf("profile exceeds maximum length of %d characters", maxProfileLength)
	}
	for _, r := range profile {
		if unicode.IsSpace(r) {
			return errors.New("profile must not contain whitespace")
		}
		if unicode.IsControl(r) {
			return errors.New("profile must not contain control characters")
		}
		if r == '+' || r == ']' {
			return fmt.Errorf("profile must not contain %q", r)
		}
	}
	return nil
}
