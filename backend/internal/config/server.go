package config

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-fuego/fuego"
	"github.com/jackc/pgx/v5/pgconn"

	"weddingdb/internal/middleware"
)

// maxBodyBytes is the JSON and form body limit; uploads keep their own
// per-file limit.
const maxBodyBytes = 1024 * 1024

func NewFuegoServer(env Env, version string) *fuego.Server {
	s := fuego.NewServer(
		fuego.WithAddr(":"+env.Port),
		// Bounds every body Fuego reads, not only the JSON bodies the route
		// middleware checks, so a huge text/plain or octet-stream POST cannot
		// exhaust memory before auth or rate limiting runs.
		fuego.WithMaxBodySize(maxBodyBytes),
		// Global middlewares wrap the whole handler, so preflights and raw Mux
		// routes (SSE, report, /uploads) get CORS headers too; fuego.Use only
		// wraps registered routes, and no OPTIONS route is registered.
		fuego.WithGlobalMiddlewares(middleware.CORSMiddleware),
		fuego.WithEngineOptions(
			fuego.WithErrorHandler(func(ctx context.Context, err error) error {
				if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
					return fuego.HTTPError{Status: http.StatusRequestEntityTooLarge, Title: "Request body too large"}
				}
				if _, ok := errors.AsType[fuego.ErrorWithStatus](err); ok {
					return fuego.ErrorHandler(ctx, err)
				}
				// lock_not_available: the wedding row lock wait hit lock_timeout.
				// The write is safe to retry once the other one finishes.
				if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "55P03" {
					return fuego.HTTPError{Status: http.StatusServiceUnavailable, Title: "Busy saving another change, please retry"}
				}
				slog.ErrorContext(ctx, "request failed", "error", err)
				return fuego.InternalServerError{Title: "Internal Server Error"}
			}),
			// The default Swagger UI loads an unpinned script from unpkg.com on
			// the app origin, which holds session tokens in sessionStorage, and the
			// spec exposes the full admin API. Serve neither in production.
			fuego.WithOpenAPIConfig(fuego.OpenAPIConfig{
				Disabled:         true,
				DisableSwaggerUI: true,
				Info: &openapi3.Info{
					Title:       "WeddingDB API",
					Description: "Wedding guest management and seating API",
					Version:     version,
				},
				UIHandler: func(specURL string) http.Handler {
					return fuego.DefaultOpenAPIHandler(specURL)
				},
			}),
		),
	)

	// SSE streams must stay open indefinitely; WriteTimeout is a whole-response
	// deadline and fuego's 30s default would kill every stream at 30s, forcing
	// a reconnect/resync loop. Keepalive pings cannot extend it.
	s.WriteTimeout = 0
	// Allow large uploads while bounding request duration.
	s.ReadTimeout = 5 * time.Minute

	// Set the public server URL in the OpenAPI spec
	if env.PublicURL != "" {
		spec := s.OutputOpenAPISpec()
		spec.Servers = openapi3.Servers{
			&openapi3.Server{URL: env.PublicURL},
		}
	}

	return s
}
