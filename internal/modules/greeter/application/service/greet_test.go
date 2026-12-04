package service

import (
	"context"
	"testing"

	"things/internal/modules/greeter/domain"
)

type fakeRepo struct {
	count int64
	saved []*domain.Greeting
}

func (f *fakeRepo) Save(ctx context.Context, greeting *domain.Greeting) error {
	f.count++
	f.saved = append(f.saved, greeting)
	return nil
}

func (f *fakeRepo) Count(ctx context.Context) (int64, error) { return f.count, nil }

func TestGreet(t *testing.T) {
	repo := &fakeRepo{}
	uc := NewGreetService(repo, "Hi, %s!")
	g, err := uc.Greet(context.Background(), "world")
	if err != nil {
		t.Fatal(err)
	}
	if g.Message != "Hi, world!" || g.Count != 1 || len(repo.saved) != 1 {
		t.Fatalf("unexpected result: %+v saved=%d", g, len(repo.saved))
	}
}

func TestGreetEmptyName(t *testing.T) {
	uc := NewGreetService(&fakeRepo{}, "Hi, %s!")
	if _, err := uc.Greet(context.Background(), ""); err != domain.ErrEmptyName {
		t.Fatalf("got %v, want %v", err, domain.ErrEmptyName)
	}
}
