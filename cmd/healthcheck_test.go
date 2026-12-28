package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/perfect-panel/server/internal/svc"
	"github.com/perfect-panel/server/internal/transport/httpserver"
	"github.com/stretchr/testify/require"
)

func TestHealthcheckAPIHeartbeat(t *testing.T) {
	// Use the real route and response envelope, without starting other services.
	engine := httpserver.New(&svc.ServiceContext{}, "127.0.0.1:0", nil).Engine()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := engine.NewContext()
		ctx.Request.SetRequestURI(r.RequestURI)
		ctx.Request.Header.SetMethod(r.Method)
		engine.ServeHTTP(r.Context(), ctx)
		w.WriteHeader(ctx.Response.StatusCode())
		_, _ = w.Write(ctx.Response.Body())
	}))
	defer s.Close()
	require.NoError(t, checkHeartbeat(t.Context(), s.URL))
}

func TestHealthcheckRejectsUnhealthyResponses(t *testing.T) {
	const ok = `{"code":200,"data":{"status":true}}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"gateway only", 404, ok},
		{"gateway fallback", 200, "<html>index</html>"},
		{"API error", 200, `{"code":500,"data":{"status":true}}`},
		{"missing heartbeat", 200, `{"code":200}`},
		{"not alive", 200, `{"code":200,"data":{"status":false}}`},
		{"oversized", 200, ok + strings.Repeat(" ", 4096)},
		{"redirect", 302, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/other" {
					_, _ = w.Write([]byte(ok))
					return
				}
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer s.Close()
			require.Error(t, checkHeartbeat(t.Context(), s.URL))
		})
	}
}

func TestHealthcheckCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer s.Close()
	require.Error(t, checkHeartbeat(ctx, s.URL))
}
