package config

import "fmt"

// ValidateVersion checks the configuration schema version.
func ValidateVersion(version int) error {
	if version != 1 {
		return fmt.Errorf("unsupported configuration version %d, expected 1", version)
	}
	return nil
}
