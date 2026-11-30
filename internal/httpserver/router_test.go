package httpserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/poiuyttq/tripgo/internal/httpserver"
)

const recoverLayer = "recover"

type instrumentationCall struct {
	layer  string
	method string
	route  string
}

func TestRouterInstrumentsMethodNotAllowedAndNotFound(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantAllow  string
		wantRoute  string
	}{
		{
			name:       "known path with unsupported method",
			method:     http.MethodGet,
			path:       "/api/v1/trips",
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodPost,
			wantRoute:  "/api/v1/trips",
		},
		{
			name:       "parameterized path with unsupported method",
			method:     http.MethodPost,
			path:       "/api/v1/trips/11111111-1111-4111-8111-111111111111",
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  http.MethodGet,
			wantRoute:  "/api/v1/trips/{tripId}",
		},
		{
			name:       "unknown path",
			method:     http.MethodGet,
			path:       "/unknown/path/123",
			wantStatus: http.StatusNotFound,
			wantRoute:  "unmatched",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []instrumentationCall
			wrap := func(layer string) func(func(*http.Request) string, http.Handler) http.Handler {
				return func(routeFor func(*http.Request) string, next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls = append(calls, instrumentationCall{layer: layer, method: r.Method, route: routeFor(r)})
						next.ServeHTTP(w, r)
					})
				}
			}
			instrumentation := httpserver.Instrumentation{
				Recover: func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls = append(calls, instrumentationCall{layer: recoverLayer, method: r.Method})
						next.ServeHTTP(w, r)
					})
				},
				Tracing: wrap("tracing"),
				Logging: wrap("logging"),
				Metrics: wrap("metrics"),
			}
			emptyHandler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
			router := httpserver.NewRouter(emptyHandler, emptyHandler, emptyHandler, emptyHandler, emptyHandler, emptyHandler, instrumentation)
			request := httptest.NewRequest(tt.method, tt.path, nil)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, tt.wantStatus)
			}
			if got := response.Header().Get("Allow"); got != tt.wantAllow {
				t.Fatalf("Allow = %q, want %q", got, tt.wantAllow)
			}
			if got := response.Header().Get("Content-Type"); got != "application/problem+json" {
				t.Fatalf("Content-Type = %q, want application/problem+json", got)
			}
			var problem struct {
				Code   string `json:"code"`
				Status int    `json:"status"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &problem); err != nil {
				t.Fatalf("decode problem response: %v", err)
			}
			if problem.Status != tt.wantStatus {
				t.Errorf("problem status = %d, want %d", problem.Status, tt.wantStatus)
			}
			wantCode := "not_found"
			if tt.wantStatus == http.StatusMethodNotAllowed {
				wantCode = "method_not_allowed"
			}
			if problem.Code != wantCode {
				t.Errorf("problem code = %q, want %q", problem.Code, wantCode)
			}
			if len(calls) != 4 {
				t.Fatalf("instrumentation calls = %d, want recover, tracing, logging, metrics", len(calls))
			}
			wantLayers := []string{recoverLayer, "tracing", "logging", "metrics"}
			for index, call := range calls {
				if call.layer != wantLayers[index] {
					t.Errorf("middleware[%d] = %q, want %q", index, call.layer, wantLayers[index])
				}
				if index == 0 {
					continue
				}
				if call.method != tt.method || call.route != tt.wantRoute {
					t.Errorf("%s labels = %s %s, want %s %s", call.layer, call.method, call.route, tt.method, tt.wantRoute)
				}
			}
		})
	}
}

func TestRouterMiddlewaresWrapMatchedRoute(t *testing.T) {
	var calls []string
	wrap := func(layer string) func(func(*http.Request) string, http.Handler) http.Handler {
		return func(routeFor func(*http.Request) string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, layer+":"+routeFor(r))
				next.ServeHTTP(w, r)
			})
		}
	}
	instrumentation := httpserver.Instrumentation{
		Recover: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, recoverLayer)
				next.ServeHTTP(w, r)
			})
		},
		Tracing: wrap("tracing"),
		Logging: wrap("logging"),
		Metrics: wrap("metrics"),
	}
	ready := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls = append(calls, "router")
	})
	router := httpserver.NewRouter(ready, ready, ready, ready, ready, ready, instrumentation)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/ready", nil))

	want := []string{recoverLayer, "tracing:/ready", "logging:/ready", "metrics:/ready", "router"}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for index := range want {
		if calls[index] != want[index] {
			t.Errorf("calls[%d] = %q, want %q", index, calls[index], want[index])
		}
	}
}

func TestRouterRegistersPositionEndpoints(t *testing.T) {
	tests := []struct {
		method     string
		wantStatus int
	}{
		{method: http.MethodPost, wantStatus: http.StatusCreated},
		{method: http.MethodGet, wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			var gotRoute string
			wrap := func(routeFor func(*http.Request) string, next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					gotRoute = routeFor(r)
					next.ServeHTTP(w, r)
				})
			}
			instrumentation := httpserver.Instrumentation{
				Recover: func(next http.Handler) http.Handler { return next },
				Tracing: wrap,
				Logging: wrap,
				Metrics: wrap,
			}
			empty := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
			createPosition := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
			})
			listPositions := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			router := httpserver.NewRouter(empty, empty, empty, empty, createPosition, listPositions, instrumentation)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(tt.method, "/api/v1/trips/11111111-1111-4111-8111-111111111111/positions", nil))

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, tt.wantStatus)
			}
			if gotRoute != "/api/v1/trips/{tripId}/positions" {
				t.Fatalf("route = %q, want position route template", gotRoute)
			}
		})
	}
}
