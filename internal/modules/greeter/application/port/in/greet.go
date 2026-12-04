package in

import (
	"context"

	"things/internal/modules/greeter/domain"
)

type GreetUseCase interface {
	Greet(ctx context.Context, name string) (*domain.Greeting, error)
}
