package handlers

import (
	"context"
	"errors"
	"testing"
	"weddingdb/internal/middleware"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRequireWeddingAccess(t *testing.T) {
	wedding := uuid.New()
	other := uuid.New()

	ctxWith := func(role string, wid *uuid.UUID) context.Context {
		ctx := context.WithValue(context.Background(), middleware.RoleKey, role)
		if wid != nil {
			ctx = context.WithValue(ctx, middleware.WeddingIDKey, wid)
		}
		return ctx
	}

	for _, tc := range []struct {
		name    string
		ctx     context.Context
		wantErr bool
	}{
		{"admin any wedding", ctxWith("admin", nil), false},
		{"user own wedding", ctxWith("user", &wedding), false},
		{"user other wedding", ctxWith("user", &other), true},
		{"user no wedding", ctxWith("user", nil), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := requireWeddingAccess(tc.ctx, wedding)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

// A Postgres lock timeout surfaces raw so the global error handler answers the
// documented 503 "Busy saving another change, please retry" instead of the
// handler's generic 500 title.
func TestInternalError_LockTimeoutStaysRetryable(t *testing.T) {
	lockErr := &pgconn.PgError{Code: "55P03"}
	got := internalError(context.Background(), lockErr, "Failed to save layout")
	if got != error(lockErr) {
		t.Fatalf("lock timeout mapped to %v, want the raw PgError", got)
	}
	other := internalError(context.Background(), errors.New("disk on fire"), "Failed to save layout")
	var httpErr fuego.InternalServerError
	if !errors.As(other, &httpErr) {
		t.Fatalf("ordinary error mapped to %T, want fuego.InternalServerError", other)
	}
	if httpErr.Title != "Failed to save layout" {
		t.Fatalf("title = %q, want generic title", httpErr.Title)
	}
}
