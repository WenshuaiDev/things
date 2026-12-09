// Package messaging defines the platform's stream, task and event delivery contracts.
package messaging

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"time"
)

var (
	ErrUnconfirmed = errors.New("publish outcome unconfirmed")
	ErrUnroutable  = errors.New("no matching queue")
	ErrClosed      = errors.New("subscription closed")
	ErrStale       = errors.New("delivery session ended")
)

const (
	Raw      = "raw"
	Standard = "standard"
)

var name = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}$`)

func ValidateName(s string) error {
	if !name.MatchString(s) {
		return fmt.Errorf("invalid messaging identifier %q", s)
	}
	return nil
}

// Partition uses FNV-1a on the UTF-8 device key. The installed partition count
// and a device's key must stay stable across retries and process restarts.
func Partition(device string, count int) (int, error) {
	if device == "" || count < 1 || count > 1024 {
		return 0, errors.New("a device and 1..1024 partitions are required")
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(device))
	return int(h.Sum32() % uint32(count)), nil
}

type Shard struct {
	Stream string
	Index  int
}

func (s Shard) Validate(count int) error {
	if (s.Stream != Raw && s.Stream != Standard) || count < 1 || count > 1024 || s.Index < 0 || s.Index >= count {
		return fmt.Errorf("invalid stream or partition %v (partition count %d)", s, count)
	}
	return nil
}

type Record struct {
	Device string
	ID     int64
	Body   []byte
}

// New records for a (shard, publisher) have strictly increasing IDs. A retry
// reuses the original IDs, bytes and order, before publishing newer records.
func ValidateBatch(s Shard, count int, records []Record) error {
	if err := s.Validate(count); err != nil {
		return err
	}
	if len(records) == 0 {
		return errors.New("empty stream batch")
	}
	for i, r := range records {
		idx, err := Partition(r.Device, count)
		if err != nil || idx != s.Index || r.ID < 0 || (i > 0 && records[i-1].ID >= r.ID) {
			return fmt.Errorf("invalid device partition or publishing ID at record %d", i)
		}
	}
	return nil
}

type Subscription struct {
	Shard
	Group string
	// Start is an inclusive native offset for a group without a checkpoint.
	// An existing group's last committed offset always takes precedence.
	Start int64
}

func (s Subscription) Validate(count int) error {
	if err := s.Shard.Validate(count); err != nil {
		return err
	}
	if s.Start < 0 {
		return errors.New("negative stream offset")
	}
	return ValidateName(s.Group)
}

type Entry struct {
	Record
	Publisher string
	Offset    int64
	// Commit acknowledges all delivered records through this position.
	// It is valid only on the active subscription session that delivered it.
	Commit func(context.Context) error
}

type Cursor interface {
	Next(context.Context) (Entry, error)
	Close() error
}

type Streams interface {
	Append(context.Context, Shard, string, []Record) error
	Subscribe(context.Context, Subscription) (Cursor, error)
}

type Message struct {
	ID   string
	Body []byte
}

func (msg Message) Validate() error {
	if msg.ID == "" || len(msg.ID) > 255 {
		return errors.New("message ID must be 1..255 bytes")
	}
	return nil
}

type Delivery struct {
	Message
	// RoutingKey is the broker key that routed this delivery to the queue.
	RoutingKey string
	// Attempt is one plus the broker failure count, including failures before
	// dead-lettering. Reason is populated for dead letters.
	Attempt int64
	Reason  string
	Ack     func() error
	Retry   func() error
}

type Receiver interface {
	Next(context.Context) (Delivery, error)
	Close() error
}

type RetryPolicy struct {
	Retries            int
	MinDelay, MaxDelay time.Duration
}

func (p RetryPolicy) Validate() error {
	invalidDelay := p.MinDelay < time.Millisecond || p.MaxDelay < p.MinDelay || p.MaxDelay > 24*time.Hour
	wholeMilliseconds := p.MinDelay%time.Millisecond == 0 && p.MaxDelay%time.Millisecond == 0
	if p.Retries < 0 || p.Retries > 10000 || invalidDelay || !wholeMilliseconds {
		return errors.New("invalid retry budget or millisecond delay bounds")
	}
	return nil
}

type TaskQueue interface {
	DeclareTask(context.Context, string, RetryPolicy) error
	Enqueue(context.Context, string, Message, time.Time) error
	Tasks(context.Context, string) (Receiver, error)
	DeadLetters(context.Context, string) (Receiver, error)
}

type EventExchange interface {
	Bind(context.Context, string, string) error
	Publish(context.Context, string, Message) error
	Events(context.Context, string) (Receiver, error)
}
