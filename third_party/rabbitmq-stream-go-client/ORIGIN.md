# RabbitMQ Stream Go client

Runtime sources from [v1.10.0](https://github.com/rabbitmq/rabbitmq-stream-go-client/tree/v1.10.0), commit `0f0d83c0c55797bd4b74c3ef85490dcbe081288b`. The upstream Go module checksum is `h1:2ZulZ39h49GTGWWtTrVk7e3QevVG+y4dBvOiqe3jMdA=`. This directory contains the upstream license, module files and production Go files in pkg/amqp, pkg/logs, pkg/message and pkg/stream.

Things adds `ProducerOptions.ExplicitPublishingIDs` in `pkg/stream/producer.go` and propagates it in `pkg/stream/client.go`. In that mode a named publisher uses the broker's normal write-authorized declaration, requires an ID per message and skips the optional sequence lookup. RabbitMQ 4.4.1 requires stream read permission for that lookup. The default behavior of other producers is unchanged. The gateway keeps its IDs in the source journal. Recheck this delta when upgrading the upstream client.

In `pkg/stream/environment.go`, Things adds an opt-in single locator connection attempt and synchronizes locator reads with reconnects. This lets a subscription stop while its broker is offline. The adapter schedules retries.

`TCPParameters.ConnectionContext` bounds DNS, dialing, authentication and partition discovery for short-lived readiness checks. Cancellation closes the probe sockets and releases waiters for protocol replies, including the SASL and tune handshake. Regular stream clients leave this field unset.

If a seed URI omits the port, dialing uses the broker's resolved default (5552 for Stream, 5551 for Stream over TLS). [RabbitMQ network ports](https://www.rabbitmq.com/docs/networking#ports)
