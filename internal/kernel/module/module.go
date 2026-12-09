// Package module is the public declaration contract for compiled Things modules.
package module

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"

	contract "github.com/WenshuaiDev/things/api/gen/go/things/contract/v1"
)

// BaseID owns the schema that bootstraps migration history and the registry.
const BaseID = "platform-base"

type Handler func(context.Context, []byte) error

type Task struct {
	ID       string                     `json:"id"`
	Category contract.OperationCategory `json:"category"`
	Handle   Handler                    `json:"-"`
}

type Subscription struct {
	ID       string                     `json:"id"`
	Event    string                     `json:"event"`
	Category contract.OperationCategory `json:"category"`
	Handle   Handler                    `json:"-"`
}

type Contribution struct {
	ID         string `json:"id"`
	Version    string `json:"version"`
	Slot       string `json:"slot"`
	Title      string `json:"title"`
	Order      int    `json:"order"`
	Permission string `json:"permission,omitempty"`
}

// Descriptor is owned by one module. Version identifies the immutable public
// declaration, independently of its SQL script versions and the binary version.
type Descriptor struct {
	ID            string         `json:"id"`
	Version       string         `json:"version"`
	Required      bool           `json:"required"`
	Schema        string         `json:"schema"`
	Dependencies  []string       `json:"dependencies,omitempty"`
	Runtimes      []string       `json:"runtimes,omitempty"`
	Migrations    fs.FS          `json:"-"`
	Services      []Service      `json:"-"`
	Tasks         []Task         `json:"tasks,omitempty"`
	Subscriptions []Subscription `json:"subscriptions,omitempty"`
	Permissions   []string       `json:"permissions,omitempty"`
	Contributions []Contribution `json:"contributions,omitempty"`
}

// MustLoad loads the build-time module declaration shipped with its SQL.
// A missing or malformed embedded manifest is a packaging error.
func MustLoad(files fs.FS) Descriptor {
	body, err := fs.ReadFile(files, "module.json")
	if err != nil {
		panic(err)
	}
	var d Descriptor
	if err := json.Unmarshal(body, &d); err != nil {
		panic(fmt.Errorf("module.json: %w", err))
	}
	d.Migrations = files
	return d
}
