package validation

import "github.com/czen/specmoor/internal/config"

// EffectiveMode returns the first specified mode in priority order.
func EffectiveMode(modes ...config.ValidationMode) config.ValidationMode {
	for _, mode := range modes {
		if mode != "" {
			return mode
		}
	}
	return config.Strict
}
