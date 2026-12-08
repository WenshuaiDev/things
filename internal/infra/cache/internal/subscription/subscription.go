// Package subscription implements the same bounded, live-only delivery for both adapters.
package subscription

import (
	"bytes"
	"context"

	"github.com/WenshuaiDev/things/internal/infra/cache"
)

type Feed struct {
	Context context.Context
	Stop    context.CancelCauseFunc
	values  chan []byte
	done    chan struct{}
}

func New(ctx context.Context) *Feed {
	life, stop := context.WithCancelCause(ctx)
	return &Feed{Context: life, Stop: stop, values: make(chan []byte, 64), done: make(chan struct{})}
}

// Never block a publisher or the client's connection reader on a slow consumer.
func (f *Feed) Offer(value []byte) {
	select {
	case f.values <- bytes.Clone(value):
	default:
		f.Stop(cache.ErrLagged)
	}
}

func (f *Feed) Next(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := context.Cause(f.Context); err != nil {
		return nil, err
	}
	select {
	case value := <-f.values:
		return value, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.Context.Done():
		return nil, context.Cause(f.Context)
	}
}

// Finish is called once by the adapter, after detaching the subscription.
func (f *Feed) Finish(err error) {
	if err == nil {
		err = cache.ErrClosed
	}
	f.Stop(err)
	close(f.done)
}

func (f *Feed) Close() {
	f.Stop(cache.ErrClosed)
	<-f.done
}
