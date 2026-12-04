package memory

import (
	"context"
	"sync"

	"things/internal/modules/greeter/application/port/out"
	"things/internal/modules/greeter/domain"
)

type Repository struct {
	mu        sync.Mutex
	greetings []*domain.Greeting
}

func NewRepository() out.GreetingRepository {
	return &Repository{}
}

func (r *Repository) Save(ctx context.Context, greeting *domain.Greeting) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.greetings = append(r.greetings, greeting)
	return nil
}

func (r *Repository) Count(ctx context.Context) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return int64(len(r.greetings)), nil
}
