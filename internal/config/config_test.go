package config_test

import (
	"testing"

	"github.com/czen/specmoor/internal/config"
)

func TestValidateVersion(t *testing.T) {
	t.Run("accepts version 1", func(t *testing.T) {
		if err := config.ValidateVersion(1); err != nil {
			t.Fatal(err)
		}
	})

	for _, version := range []int{0, -1, 2} {
		if err := config.ValidateVersion(version); err == nil {
			t.Errorf("ValidateVersion(%d) accepted an unsupported version", version)
		}
	}
}
