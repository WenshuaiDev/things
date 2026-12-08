// Package infra defines interfaces used by the platform's modules.
package infra

import "context"

// Transactor groups the participating repository operations into one business use case.
// Repositories use the context provided to the callback. Nested calls join its transaction.
type Transactor interface {
	WithinTx(context.Context, func(context.Context) error) error
}
