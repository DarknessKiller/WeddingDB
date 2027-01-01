package handlers

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"weddingdb/internal/middleware"
	"weddingdb/internal/utils"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// AdminIDFromContext extracts admin ID from the request context.
func AdminIDFromContext(ctx context.Context) uuid.UUID {
	v, _ := ctx.Value(middleware.AdminIDKey).(uuid.UUID)
	return v
}

// WeddingIDFromContext extracts wedding ID from the request context.
func WeddingIDFromContext(ctx context.Context) *uuid.UUID {
	v, _ := ctx.Value(middleware.WeddingIDKey).(*uuid.UUID)
	return v
}

// RoleFromContext extracts role from the request context.
func RoleFromContext(ctx context.Context) string {
	v, _ := ctx.Value(middleware.RoleKey).(string)
	return v
}

// DecodeWID parses a UUID from the path param "wid", supporting base64-encoded IDs.
func DecodeWID(c interface{ PathParam(string) string }) (uuid.UUID, error) {
	return utils.DecodeUUID(c.PathParam("wid"))
}

// DecodeID parses a UUID from a base64-encoded string.
func DecodeID(s string) (uuid.UUID, error) {
	return utils.DecodeUUID(s)
}

// requireAdmin returns an error if the caller is not admin.
func requireAdmin(ctx context.Context) error {
	if RoleFromContext(ctx) != "admin" {
		return errForbidden("admin role required")
	}
	return nil
}

// requireWeddingAccess returns nil if the caller has access to the given wedding.
// admin has access to all weddings; user only to the one in their JWT.
func requireWeddingAccess(ctx context.Context, weddingID uuid.UUID) error {
	role := RoleFromContext(ctx)
	if role == "admin" {
		return nil
	}
	jwtWid := WeddingIDFromContext(ctx)
	if jwtWid == nil {
		return errForbidden("no wedding scope")
	}
	if *jwtWid != weddingID {
		return errForbidden("access denied to this wedding")
	}
	return nil
}

// isEmailUniqueViolation reports whether err came from the admin email unique
// index, so a concurrent duplicate maps to 409 without blaming an unrelated
// constraint (such as a duplicate wedding grant) on the email.
func isEmailUniqueViolation(err error) bool {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.Code == "23505" &&
			(pgErr.ConstraintName == "idx_admin_users_email" || pgErr.ConstraintName == "idx_admin_users_email_lower")
	}
	// sqlite, used in tests, exposes the column but not a constraint name.
	return strings.Contains(err.Error(), "UNIQUE constraint failed: admin_users.email")
}

type forbiddenError struct{ msg string }

func (e forbiddenError) Error() string { return e.msg }

func errForbidden(msg string) error { return forbiddenError{msg} }

// internalError logs err and answers a typed 500, except a Postgres lock
// timeout (55P03): returning that error raw lets the global error handler
// answer the documented 503 "Busy saving another change, please retry".
func internalError(ctx context.Context, err error, title string) error {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "55P03" {
		return err
	}
	slog.ErrorContext(ctx, title, "err", err)
	return fuego.InternalServerError{Title: title}
}
