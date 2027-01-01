package tracing

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"weddingdb/internal/testutil"
)

func TestSetupDisabledByDefault(t *testing.T) {
	t.Setenv("OTEL_ENABLED", "")
	shutdown, ok := Setup("test")
	if ok || shutdown != nil {
		t.Fatalf("Setup with OTEL_ENABLED unset: ok=%v shutdownSet=%v, want false nil", ok, shutdown != nil)
	}
}

// captureTraces returns an OTLP/HTTP collector that accepts export requests and
// reports the path each one hit.
func captureTraces(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var (
		mu    sync.Mutex
		paths []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

// exportOne enables tracing, records one span, and flushes the batch so the
// exporter has sent its request before the test checks the collector.
func exportOne(t *testing.T) {
	t.Helper()
	t.Setenv("OTEL_ENABLED", "true")
	shutdown, ok := Setup("test")
	if !ok {
		t.Fatal("Setup returned disabled with OTEL_ENABLED=true")
	}
	defer otel.SetTracerProvider(nil)
	_, span := otel.Tracer(tracerName).Start(context.Background(), "export-test")
	span.End()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	testutil.NoErr(t, shutdown(ctx))
}

// A path-less OTEL_EXPORTER_OTLP_ENDPOINT is a base URL and must get the OTLP
// traces path appended. WithEndpointURL posts to / as-is, which Jaeger answers
// with 404 and the spans are silently dropped.
func TestSetupExportEndpoint(t *testing.T) {
	t.Run("base URL without path", func(t *testing.T) {
		srv, paths := captureTraces(t)
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
		exportOne(t)
		if got := paths(); len(got) != 1 || got[0] != "/v1/traces" {
			t.Fatalf("export paths = %v, want [/v1/traces]", got)
		}
	})

	t.Run("base URL with path kept", func(t *testing.T) {
		srv, paths := captureTraces(t)
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL+"/v1/traces")
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
		exportOne(t)
		if got := paths(); len(got) != 1 || got[0] != "/v1/traces" {
			t.Fatalf("export paths = %v, want [/v1/traces]", got)
		}
	})

	t.Run("traces endpoint wins and is used as-is", func(t *testing.T) {
		base, basePaths := captureTraces(t)
		traces, tracesPaths := captureTraces(t)
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", base.URL)
		t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", traces.URL+"/custom/traces")
		exportOne(t)
		if got := tracesPaths(); len(got) != 1 || got[0] != "/custom/traces" {
			t.Fatalf("traces endpoint paths = %v, want [/custom/traces]", got)
		}
		if got := basePaths(); len(got) != 0 {
			t.Fatalf("base endpoint received %v, want none", got)
		}
	})
}

func TestMiddlewareDoesNotBreakHandler(t *testing.T) {
	// Register a no-op provider + propagator so middleware spans are local-only.
	otel.SetTracerProvider(sdktrace.NewTracerProvider())
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer func() {
		otel.SetTracerProvider(nil)
		otel.SetTextMapPropagator(nil)
	}()

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/weddings/{wid}/guests", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestGormPluginRecordsSQLWithEnv(t *testing.T) {
	exp := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(exp)))
	defer otel.SetTracerProvider(nil)

	t.Setenv("OTEL_LOG_SQL", "all")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Use(NewGormPlugin()); err != nil {
		t.Fatalf("register plugin: %v", err)
	}

	type item struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	if err := db.AutoMigrate(&item{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	ctx, span := otel.Tracer("test").Start(context.Background(), "root")
	db = db.WithContext(ctx)
	if err := db.Create(&item{Name: "x"}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	var got item
	if err := db.First(&got, 1).Error; err != nil {
		t.Fatalf("first: %v", err)
	}
	span.End()
	time.Sleep(50 * time.Millisecond)

	sawSQL := false
	for _, s := range exp.Ended() {
		if s.Name() != "gorm.query" {
			continue
		}
		for _, e := range s.Events() {
			for _, kv := range e.Attributes {
				if string(kv.Key) == "db.query.text" && kv.Value.AsString() != "" {
					sawSQL = true
				}
			}
		}
	}
	if !sawSQL {
		t.Fatalf("no gorm.query span with non-empty db.query.text; spans: %v", exp.Ended())
	}
}

func TestGormPluginNoSQLWithoutEnv(t *testing.T) {
	exp := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(exp)))
	defer otel.SetTracerProvider(nil)

	t.Setenv("OTEL_LOG_SQL", "")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Use(NewGormPlugin()); err != nil {
		t.Fatalf("register plugin: %v", err)
	}

	type item struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	if err := db.AutoMigrate(&item{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	ctx, span := otel.Tracer("test").Start(context.Background(), "root")
	db = db.WithContext(ctx)
	if err := db.Create(&item{Name: "x"}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	var got item
	if err := db.First(&got, 1).Error; err != nil {
		t.Fatalf("first: %v", err)
	}
	span.End()
	time.Sleep(50 * time.Millisecond)

	for _, s := range exp.Ended() {
		if s.Name() != "gorm.query" {
			continue
		}
		for _, e := range s.Events() {
			for _, kv := range e.Attributes {
				if string(kv.Key) == "db.query.text" {
					t.Fatalf("gorm.query span has db.query.text without OTEL_LOG_SQL=all: %v", e.Attributes)
				}
			}
		}
	}
}

func TestGormPluginNoRowsNoPanic(t *testing.T) {
	otel.SetTracerProvider(sdktrace.NewTracerProvider())
	defer func() { otel.SetTracerProvider(nil) }()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Use(NewGormPlugin()); err != nil {
		t.Fatalf("register plugin: %v", err)
	}

	type item struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	if err := db.AutoMigrate(&item{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// First query: no rows. Must not panic; ErrRecordNotFound is expected.
	var missing item
	if err := db.First(&missing, 999).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("First(nonexistent) error = %v, want ErrRecordNotFound", err)
	}

	// Second query: existing row must still work after the no-rows path.
	if err := db.Create(&item{Name: "existing"}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	var found item
	if err := db.First(&found, 1).Error; err != nil {
		t.Fatalf("First(existing) error = %v, want row", err)
	}
	if found.Name != "existing" {
		t.Fatalf("First(existing) name = %q, want %q", found.Name, "existing")
	}
}

func TestMiddlewareSpanNameAndBodies(t *testing.T) {
	otel.SetTracerProvider(sdktrace.NewTracerProvider())
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer func() { otel.SetTracerProvider(nil); otel.SetTextMapPropagator(nil) }()

	t.Setenv("OTEL_LOG_BODY", "all")
	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Body must be readable after middleware capture.
		b, err := io.ReadAll(r.Body)
		testutil.NoErr(t, err)
		if string(b) != `{"user":"x"}` {
			t.Errorf("downstream handler got mangled body: %q", string(b))
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"ok":true}`)); err != nil {
			t.Errorf("write body: %v", err)
		}
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"user":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Body.String() != `{"ok":true}` {
		t.Fatalf("response body = %q", rec.Body.String())
	}
}

func TestBodyAttrMasksPassword(t *testing.T) {
	in := []byte(`{"email":"x@y.z","password":"hunter2"}`)
	got := maskPassword(in)
	if strings.Contains(got, "hunter2") {
		t.Fatalf("password leaked into span body: %s", got)
	}
	if !strings.Contains(got, `"password":"***"`) {
		t.Fatalf("password not masked: %s", got)
	}
	if !strings.Contains(got, "x@y.z") {
		t.Fatalf("other fields lost: %s", got)
	}

	// Case-insensitive key, nested bodies, non-JSON: pass-through untouched.
	if got := maskPassword([]byte(`{"PASSWORD":"p"}`)); strings.Contains(got, "p") {
		t.Fatalf("PASSWORD not masked: %s", got)
	}
	if got := maskPassword([]byte(`not json`)); got != "not json" {
		t.Fatalf("non-JSON body mangled: %s", got)
	}
	if got := maskPassword([]byte(`{"name":"x"}`)); got != `{"name":"x"}` {
		t.Fatalf("JSON without password mangled: %s", got)
	}
}

// A body over the 8 KiB capture cap must not leak a password that sits inside
// the truncated head, and the handler must still receive the whole body.
func TestTruncatedBodyIsMaskedAndForwarded(t *testing.T) {
	exp := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(exp)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer func() { otel.SetTracerProvider(nil); otel.SetTextMapPropagator(nil) }()
	t.Setenv("OTEL_LOG_BODY", "all")

	const secret = "correct-horse-battery-staple"
	body := `{"password":"` + secret + `","pad":"` + strings.Repeat("x", maxBodyLog) + `"}`
	var gotBody string
	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("handler read body: %v", err)
		}
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/users", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	if gotBody != body {
		t.Fatalf("handler got %d bytes, want full %d-byte body", len(gotBody), len(body))
	}
	spans := exp.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	for _, ev := range spans[0].Events() {
		for _, attr := range ev.Attributes {
			if strings.Contains(attr.Value.AsString(), secret) {
				t.Fatalf("password leaked into span event %q", ev.Name)
			}
		}
	}
	if !strings.Contains(spans[0].Events()[0].Attributes[0].Value.AsString(), "***") {
		t.Fatal("password field was not masked")
	}
}

func TestMiddlewareCapturesPattern(t *testing.T) {
	otel.SetTracerProvider(sdktrace.NewTracerProvider())
	defer func() { otel.SetTracerProvider(nil) }()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/weddings/{wid}/guests", func(w http.ResponseWriter, r *http.Request) {
		if r.Pattern != "POST /api/weddings/{wid}/guests" {
			t.Errorf("pattern inside handler = %q", r.Pattern)
		}
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/api/weddings/abc/guests", nil)
	mux.ServeHTTP(httptest.NewRecorder(), req)
}

func TestMiddlewareSkipsAuthBodies(t *testing.T) {
	exp := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(exp)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer func() { otel.SetTracerProvider(nil); otel.SetTextMapPropagator(nil) }()
	t.Setenv("OTEL_LOG_BODY", "all")

	handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"accessToken":"secret-token"}`)); err != nil {
			t.Errorf("write body: %v", err)
		}
	}))
	for _, path := range []string{"/api/auth/login", "/api/weddings/abc/guests"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"name":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}

	spans := exp.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	if n := len(spans[0].Events()); n != 0 {
		t.Errorf("auth span recorded %d body events, want 0", n)
	}
	if n := len(spans[1].Events()); n != 2 {
		t.Errorf("non-auth span recorded %d body events, want 2", n)
	}
}
