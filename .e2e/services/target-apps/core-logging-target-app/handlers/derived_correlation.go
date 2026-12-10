// Copyright 2025-2026 Patrick J. Scruggs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package handlers

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http"
	"os"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// probeTraceHandler follows the Google sample's pattern of embedding the
// underlying handler and overriding Handle to attach context-derived fields.
type probeTraceHandler struct{ slog.Handler }

// Handle adds the current span context to the log record before writing it.
func (h probeTraceHandler) Handle(ctx context.Context, record slog.Record) error {
	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		record.AddAttrs(
			slog.String("logging.googleapis.com/trace", span.TraceID().String()),
			slog.String("logging.googleapis.com/spanId", span.SpanID().String()),
			slog.Bool("logging.googleapis.com/trace_sampled", span.IsSampled()),
		)
	}
	return h.Handler.Handle(ctx, record)
}

// LogDerivedCorrelation writes matching records through slogcp and JSON handler controls.
func (h *CoreLoggingHandler) LogDerivedCorrelation(w http.ResponseWriter, r *http.Request) {
	request, err := decodeLogRequest(w, r)
	if err != nil {
		return
	}
	// Use a deterministic span independent of Cloud Run's HTTP request trace.
	digest := sha256.Sum256([]byte(request.TestID))
	ctx := trace.ContextWithSpanContext(r.Context(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID(digest[:16]),
		SpanID:     trace.SpanID(digest[16:24]),
		TraceFlags: trace.FlagsSampled,
	}))
	sampleHandler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.LevelKey {
				attr.Key = "severity"
			}
			return attr
		},
	})
	sample := slog.New(probeTraceHandler{Handler: sampleHandler})
	groupedSample := slog.New(probeTraceHandler{Handler: sampleHandler.WithGroup("request")})
	for _, probe := range []struct {
		name   string
		logger *slog.Logger
	}{
		{"slogcp-root", h.logger},
		{"slogcp-with", h.logger.With("component", "probe")},
		{"slogcp-group", h.logger.WithGroup("request")},
		{"slogcp-group-with", h.logger.WithGroup("request").With("component", "probe")},
		{"sample-root", sample},
		{"sample-with", sample.With("component", "probe")},
		{"sample-group", sample.WithGroup("request")},
		{"sample-nested-trace", groupedSample},
	} {
		probe.logger.InfoContext(ctx, request.TestID+"-"+probe.name, "fixture", true)
	}
	respondJSON(w, logResponse{
		Success: true, Message: request.Message, Severity: "INFO",
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	})
}
