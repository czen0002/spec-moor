package runtime

import (
	"mime"
	"strconv"
	"strings"

	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/validation"
)

func parsePrefer(lines []string) generator.Preference {
	var preferred generator.Preference
	for _, line := range lines {
		for _, entry := range validation.SplitHeaderList(line) {
			key, _, _ := strings.Cut(entry, "=")
			key = strings.ToLower(strings.TrimSpace(key))
			if key != "code" && key != "example" {
				continue
			}
			_, values, err := mime.ParseMediaType("preference;" + entry)
			if err != nil {
				continue
			}
			value := values[key]
			switch key {
			case "code":
				code, _ := strconv.Atoi(value)
				if preferred.Code == 0 && len(value) == 3 && code >= 100 && code <= 599 {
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

func preferenceApplied(preferred generator.Preference) string {
	var applied []string
	if preferred.Code != 0 {
		applied = append(applied, "code="+strconv.Itoa(preferred.Code))
	}
	if preferred.Example != "" {
		value := mime.FormatMediaType("preference", map[string]string{"example": preferred.Example})
		applied = append(applied, strings.TrimPrefix(value, "preference; "))
	}
	return strings.Join(applied, ", ")
}
