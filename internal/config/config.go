package config

import (
	"errors"
	"fmt"
	"time"
)

type Config struct {
	Workers      int
	Queue        int
	MaxLineBytes int
	MaxEvents    int
	Timeout      time.Duration
	HashTimeout  time.Duration
}

const MaxHashTimeout = 2 * time.Second

func Default() Config {
	return Config{
		Workers:      4,
		Queue:        8,
		MaxLineBytes: 65536,
		MaxEvents:    1000,
		Timeout:      5 * time.Second,
		HashTimeout:  MaxHashTimeout,
	}
}

var ErrInvalidConfig = errors.New("invalid config")

func (c Config) Validate() error {
	if c.Workers < 1 || c.Workers > 16 {
		return fmt.Errorf("config workers: %w", ErrInvalidConfig)
	}
	if c.Queue < 1 || c.Queue > 64 {
		return fmt.Errorf("config queue: %w", ErrInvalidConfig)
	}
	if c.MaxLineBytes < 128 || c.MaxLineBytes > 65536 {
		return fmt.Errorf("config maxlinebytes: %w", ErrInvalidConfig)
	}
	if c.MaxEvents < 1 || c.MaxEvents > 1000 {
		return fmt.Errorf("config maxevents: %w", ErrInvalidConfig)
	}
	if c.Timeout < 100*time.Millisecond || c.Timeout > 30*time.Second {
		return fmt.Errorf("config timeout: %w", ErrInvalidConfig)
	}
	if c.HashTimeout <= 0 || c.HashTimeout > MaxHashTimeout {
		return fmt.Errorf("config hash timeout: %w", ErrInvalidConfig)
	}
	return nil
}
