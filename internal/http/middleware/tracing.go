package middleware

import (
	"errors"
	"fmt"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/poiuyttq/tripgo/internal/requesttrace"
)

func Tracing(provider trace.TracerProvider, propagator propagation.TextMapPropagator, routeFor func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return otelhttp.NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			route := routeFor(r)
			span := trace.SpanFromContext(r.Context())
			spanContext := span.SpanContext()
			if spanContext.IsValid() {
				requesttrace.Set(r.Context(), spanContext.TraceID().String(), spanContext.SpanID().String())
			}
			span.SetAttributes(attribute.String("http.route", route))
			writer := newResponseWriter(w)
			completed := false
			defer func() {
				if !completed {
					span.RecordError(errors.New("HTTP handler panicked"))
					span.SetStatus(codes.Error, "HTTP handler panicked")
					span.SetAttributes(attribute.String("error.type", "panic"))
					return
				}
				if writer.status >= http.StatusInternalServerError {
					span.SetStatus(codes.Error, http.StatusText(writer.status))
					span.SetAttributes(attribute.String("error.type", "http.server.error"))
				}
			}()
			next.ServeHTTP(writer, r)
			completed = true
		}), "HTTP request",
			otelhttp.WithTracerProvider(provider),
			otelhttp.WithMeterProvider(metricnoop.NewMeterProvider()),
			otelhttp.WithPropagators(propagator),
			otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
				return fmt.Sprintf("%s %s", r.Method, routeFor(r))
			}),
		)
	}
}
