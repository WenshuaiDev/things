package apiserver

import (
	"errors"

	"things/internal/modules/greeter"
	"things/internal/platform/config"
	platformlog "things/internal/platform/log"
	"things/internal/platform/server"
)

type Config struct {
	Log     platformlog.Config `yaml:"log"`
	HTTP    server.HTTPConfig  `yaml:"http"`
	GRPC    server.GRPCConfig  `yaml:"grpc"`
	Greeter greeter.Config     `yaml:"greeter"`
}

func (c Config) Validate() error {
	return errors.Join(
		config.Section("log", c.Log.Validate()),
		config.Section("http", c.HTTP.Validate()),
		config.Section("grpc", c.GRPC.Validate()),
		config.Section("greeter", c.Greeter.Validate()),
	)
}
