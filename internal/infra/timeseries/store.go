// Package timeseries defines the scalar measurement storage contract.
package timeseries

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
)

// A version identifies immutable contents for one (point, observation) pair.
// A changed value must receive a higher version, including during replay.
type Sample struct {
	PointID    uuid.UUID
	ObservedAt time.Time
	Value      float64
	Version    uint64
}

// A retry must reuse the same ID, samples and order. A new batch needs a new ID.
type Batch struct {
	ID      string
	Samples []Sample
}

// Window selects observation times in [Start, End), to microsecond precision.
type Window struct{ Start, End time.Time }

type Stats struct {
	Count               uint64
	Min, Max, Sum, Mean float64
}

// A successful write is acknowledged by the receiving ClickHouse server.
// On ErrUnconfirmed the caller retains the batch for an identical retry.
// Reads return the highest visible version on the selected replica.
type Store interface {
	WriteBatch(context.Context, Batch) error
	ReadPoint(context.Context, uuid.UUID, Window) ([]Sample, error)
	Aggregate(context.Context, []uuid.UUID, Window) (Stats, error)
}

var ErrUnconfirmed = errors.New("time series write outcome unconfirmed")

// DateTime64 starts in 1900. The native Go driver's time.Time encoding passes
// through UnixNano, so later instants must be rejected before they wrap around.
var earliest = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
var endExclusive = time.Unix(0, math.MaxInt64).Truncate(time.Microsecond).Add(time.Microsecond)

func (b Batch) Validate() error {
	if b.ID == "" || len(b.Samples) == 0 {
		return errors.New("write requires a batch ID and samples")
	}
	for i, s := range b.Samples {
		t := s.ObservedAt
		if s.PointID == uuid.Nil || t.Before(earliest) || !t.Before(endExclusive) || t.Nanosecond()%1000 != 0 || s.Version == 0 || math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
			return fmt.Errorf("invalid point, observation time, value or version at sample %d", i)
		}
	}
	return nil
}

func (w Window) Validate(points []uuid.UUID) error {
	if len(points) == 0 || !w.Start.Before(w.End) || w.Start.Before(earliest) || w.End.After(endExclusive) || w.Start.Nanosecond()%1000 != 0 || w.End.Nanosecond()%1000 != 0 {
		return errors.New("query requires points and an increasing microsecond time window")
	}
	for _, id := range points {
		if id == uuid.Nil {
			return errors.New("empty measurement point ID")
		}
	}
	return nil
}
