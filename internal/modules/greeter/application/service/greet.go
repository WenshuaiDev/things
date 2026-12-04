package service

import (
	"context"

	"things/internal/modules/greeter/application/port/in"
	"things/internal/modules/greeter/application/port/out"
	"things/internal/modules/greeter/domain"
)

type GreetService struct {
	repo     out.GreetingRepository
	template string
}

func NewGreetService(repo out.GreetingRepository, template string) in.GreetUseCase {
	return &GreetService{repo: repo, template: template}
}

func (s *GreetService) Greet(ctx context.Context, name string) (*domain.Greeting, error) {
	count, err := s.repo.Count(ctx)
	if err != nil {
		return nil, err
	}
	greeting, err := domain.NewGreeting(s.template, name, count+1)
	if err != nil {
		return nil, err
	}
	if err := s.repo.Save(ctx, greeting); err != nil {
		return nil, err
	}
	return greeting, nil
}
