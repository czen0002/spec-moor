package runtime

import (
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/validation"
)

// ParsePrefer selects the first supported code and example preferences.
func ParsePrefer(lines []string) generator.Preference {
	var preferred generator.Preference
	for _, line := range lines {
		for _, entry := range validation.SplitHeaderList(line) {
			key, raw, hasValue := strings.Cut(entry, "=")
			key = strings.ToLower(strings.Trim(key, " \t"))
			if !hasValue || key != "code" && key != "example" {
				continue
			}
			value, rest, ok := validation.ParseHeaderWord(strings.TrimLeft(raw, " \t"))
			rest = strings.TrimLeft(rest, " \t")
			if !ok || rest != "" && !strings.HasPrefix(rest, ";") {
				continue
			}
			switch key {
			case "code":
				code, _ := strconv.Atoi(value)
				if preferred.Code == 0 && len(value) == 3 && code >= 200 && code <= 599 {
					preferred.Code = code
				}
			case "example":
				if preferred.Example == "" {
					preferred.Example = value
				}
			}
		}
	}
	return preferred
}
