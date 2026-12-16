package middleware

import (
	"context"
	"net/http"
	"time"
)

type RequestMetrics interface {
	RequestStarted(ctx context.Context, method, route string)
	RequestFinished(ctx context.Context, method, route string, status int, duration time.Duration)
}

func Metrics(metrics RequestMetrics, routeFor func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			startedAt := time.Now()
			writer := newResponseWriter(w)
			route := routeFor(r)
			metrics.RequestStarted(r.Context(), r.Method, route)
			completed := false
			defer func() {
				status := writer.status
				if !completed {
					status = http.StatusInternalServerError
				}
				metrics.RequestFinished(r.Context(), r.Method, route, status, time.Since(startedAt))
			}()
			next.ServeHTTP(writer, r)
			completed = true
		})
	}
}
