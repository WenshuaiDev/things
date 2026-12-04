package worker

import (
	"errors"
	"fmt"
	"time"

	"things/internal/modules/greeter"
	"things/internal/platform/config"
	"things/internal/platform/job"
	platformlog "things/internal/platform/log"
)

type Config struct {
	Log     platformlog.Config `yaml:"log"`
	Job     job.Config         `yaml:"job"`
	Greeter greeter.Config     `yaml:"greeter"`
	Worker  WorkerConfig       `yaml:"worker"`
}

type WorkerConfig struct {
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"`
}

func (c WorkerConfig) Validate() error {
	if c.HeartbeatInterval <= 0 {
		return fmt.Errorf("heartbeat_interval %s must be greater than 0", c.HeartbeatInterval)
	}
	return nil
}

func (c Config) Validate() error {
	return errors.Join(
		config.Section("log", c.Log.Validate()),
		config.Section("job", c.Job.Validate()),
		config.Section("greeter", c.Greeter.Validate()),
		config.Section("worker", c.Worker.Validate()),
	)
}
