package tracing

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServerTimingHeaderBeforeFirstWrite(t *testing.T) {
	for name, handler := range map[string]http.Handler{
		"explicit status": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			if _, err := io.WriteString(w, "ok"); err != nil {
				t.Errorf("write body: %v", err)
			}
		}),
		"implicit status": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := io.WriteString(w, "ok"); err != nil {
				t.Errorf("write body: %v", err)
			}
		}),
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(ServerTimingMiddleware(handler))
			defer srv.Close()

			resp, err := http.Get(srv.URL)
			if err != nil {
				t.Fatalf("GET: %v", err)
			}
			defer func() {
				if err := resp.Body.Close(); err != nil {
					t.Errorf("close body: %v", err)
				}
			}()
			if got := resp.Header.Get("Server-Timing"); got == "" {
				t.Fatal("Server-Timing header missing from client response")
			}
		})
	}
}
