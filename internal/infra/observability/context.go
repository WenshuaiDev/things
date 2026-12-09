// Package observability carries correlation IDs across transport and handler boundaries.
package observability

import (
	"context"
	"log/slog"
)

type IDs struct{ Request, Task, RawRecord string }
type contextKey struct{}

func WithIDs(ctx context.Context, ids IDs) context.Context {
	return context.WithValue(ctx, contextKey{}, ids)
}

func From(ctx context.Context) IDs {
	ids, _ := ctx.Value(contextKey{}).(IDs)
	return ids
}

func Logger(ctx context.Context, log *slog.Logger) *slog.Logger {
	ids := From(ctx)
	if ids.Request != "" {
		log = log.With("request_id", ids.Request)
	}
	if ids.Task != "" {
		log = log.With("task_id", ids.Task)
	}
	if ids.RawRecord != "" {
		log = log.With("raw_record_id", ids.RawRecord)
	}
	return log
}
