package out

import (
	"context"

	"things/internal/modules/greeter/domain"
)

type GreetingRepository interface {
	Save(ctx context.Context, greeting *domain.Greeting) error
	Count(ctx context.Context) (int64, error)
}
