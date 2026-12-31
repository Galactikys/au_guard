package config_test

import (
	"errors"
	"example.org/auguard/internal/config"
	"testing"
	"time"
)

func TestDefault(t *testing.T) {
	if err := config.Default().Validate(); err != nil {
		t.Fatal(err)
	}
}
func TestBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		min, max int64
		set      func(*config.Config, int64)
	}{
		{"Workers", 1, 16, func(c *config.Config, v int64) { c.Workers = int(v) }},
		{"Queue", 1, 64, func(c *config.Config, v int64) { c.Queue = int(v) }},
		{"MaxLineBytes", 128, 65536, func(c *config.Config, v int64) { c.MaxLineBytes = int(v) }},
		{"MaxEvents", 1, 1000, func(c *config.Config, v int64) { c.MaxEvents = int(v) }},
		{"Timeout", int64(100 * time.Millisecond), int64(30 * time.Second), func(c *config.Config, v int64) { c.Timeout = time.Duration(v) }},
		{"HashTimeout", 1, int64(config.MaxHashTimeout), func(c *config.Config, v int64) { c.HashTimeout = time.Duration(v) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, v := range []int64{tc.min - 1, tc.min, tc.max, tc.max + 1} {
				c := config.Default()
				tc.set(&c, v)
				err := c.Validate()
				if v < tc.min || v > tc.max {
					if !errors.Is(err, config.ErrInvalidConfig) {
						t.Fatalf("%d: expected invalid config, got %v", v, err)
					}
				} else if err != nil {
					t.Fatalf("%d: %v", v, err)
				}
			}
		})
	}
}
