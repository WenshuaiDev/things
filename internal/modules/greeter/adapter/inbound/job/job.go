package job

import (
	"context"

	"log/slog"
	"things/internal/modules/greeter/application/port/in"
)

func NewHandler(useCase in.GreetUseCase, logger *slog.Logger) func(context.Context) error {
	return func(ctx context.Context) error {
		greeting, err := useCase.Greet(ctx, "job")
		if err != nil {
			return err
		}
		logger.InfoContext(ctx, "greeter job completed", "count", greeting.Count)
		return nil
	}
}
