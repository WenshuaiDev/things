package rabbitmq

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

func ValidateEndpoint(raw string, streams bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User == nil || u.User.Username() == "" {
		return errors.New("RabbitMQ endpoint requires a host and runtime credentials")
	}
	schemes := []string{"amqp", "amqps"}
	if streams {
		schemes = []string{"rabbitmq-stream", "rabbitmq-stream+tls"}
	}
	if !slices.Contains(schemes, u.Scheme) {
		return errors.New("invalid RabbitMQ endpoint scheme")
	}
	return nil
}

// CheckStreams authenticates a Stream connection to the configured vhost. The
// pipeline also checks its super streams. The gateway has write-only stream rights.
func CheckStreams(ctx context.Context, raw string, partitions int, pipeline bool) error {
	timeout := 3 * time.Second
	if end, ok := ctx.Deadline(); ok {
		timeout = time.Until(end)
	}
	if timeout <= 0 {
		return context.DeadlineExceeded
	}
	options := stream.NewEnvironmentOptions().SetUri(raw).SetRPCTimeout(timeout)
	options.SingleLocatorAttempt = true
	options.TCPParameters.ConnectionContext = ctx
	env, err := stream.NewEnvironment(options)
	if err != nil {
		return errors.New("stream authentication or connection unavailable")
	}
	defer env.Close()
	if !pipeline {
		return nil
	}
	for _, name := range []string{"things.raw", "things.standard"} {
		parts, err := env.QueryPartitions(name)
		if err != nil || len(parts) != partitions {
			return fmt.Errorf("%s requires %d installed partitions", name, partitions)
		}
		for i := range partitions {
			if !slices.Contains(parts, fmt.Sprintf("%s-%d", name, i)) {
				return fmt.Errorf("%s missing partition %d", name, i)
			}
		}
	}
	return nil
}

// Bound the handshake to its caller, then keep the socket until its owner stops.
// amqp091 clears the handshake deadline when negotiation completes.
type ownedSocket struct {
	net.Conn
	detach func() bool
}

func (c *ownedSocket) Close() error {
	c.detach()
	return c.Conn.Close()
}

func dialAMQP(ctx, life context.Context, endpoint string, secure *tls.Config) (*amqp.Connection, error) {
	if secure != nil {
		secure = secure.Clone()
	}
	var stopHandshake func() bool
	conn, err := amqp.DialConfig(endpoint, amqp.Config{
		TLSClientConfig: secure,
		Heartbeat:       5 * time.Second,
		Dial: func(network, address string) (net.Conn, error) {
			c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				c.Close()
				return nil, err
			}
			closeSocket := func() { _ = c.Close() }
			stopHandshake = context.AfterFunc(ctx, closeSocket)
			return &ownedSocket{c, context.AfterFunc(life, closeSocket)}, nil
		},
	})
	if stopHandshake != nil {
		stopHandshake()
	}
	if err == nil && ctx.Err() != nil {
		_ = conn.Close()
		return nil, ctx.Err()
	}
	return conn, err
}

func CheckAMQP(ctx context.Context, endpoint string, tasks, subscriptions []string) error {
	conn, err := dialAMQP(ctx, ctx, endpoint, nil)
	if err != nil {
		return errors.New("AMQP authentication or connection unavailable")
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		return errors.New("AMQP channel unavailable")
	}
	for _, group := range []struct {
		prefix string
		names  []string
	}{{"things.task.", tasks}, {"things.sub.", subscriptions}} {
		for _, id := range group.names {
			queue := group.prefix + id
			if _, err := ch.QueueInspect(queue); err != nil {
				return fmt.Errorf("AMQP queue %s unavailable", queue)
			}
		}
	}
	return ch.Close()
}
