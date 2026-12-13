package libopenapi

import (
	rand "math/rand/v2"
	"unicode/utf8"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/pb33f/jsonschema/v6"
	"github.com/pb33f/libopenapi/datamodel/high/base"
)

func (v *requestValidator) responseFormats() map[string]*jsonschema.Format {
	formats := make(map[string]*jsonschema.Format)
	seen := make(map[*jsonschema.Schema]bool)
	for _, operation := range v.responses {
		for _, declaration := range operation.declarations {
			for _, media := range declaration.media {
				if seen[media.compiled] {
					continue
				}
				seen[media.compiled] = true
				walkResponseSchemas(media.compiled, func(schema *jsonschema.Schema) {
					if schema.Format != nil {
						formats[schema.Format.Name] = schema.Format
					}
				})
			}
		}
	}
	return formats
}

func enrichmentFaker(seed int64) *gofakeit.Faker {
	// Pass a local PCG so the seed value zero is deterministic as well.
	value := uint64(seed)
	return gofakeit.NewFaker(rand.NewPCG(value, value), false)
}

func (v *requestValidator) enrichString(faker *gofakeit.Faker, name, value string, parts []*base.Schema) string {
	if faker == nil || len(parts) == 0 {
		return value
	}
	for _, part := range parts {
		if part.Const != nil || len(part.Enum) > 0 || part.Pattern != "" {
			return value
		}
	}

	var candidate string
	switch name {
	case "email":
		candidate = faker.Email()
	case "firstName":
		candidate = faker.FirstName()
	case "lastName":
		candidate = faker.LastName()
	case "phoneNumber":
		candidate = faker.Phone()
	case "uuid":
		candidate = faker.UUID()
	case "postcode":
		candidate = faker.Zip()
	default:
		return value
	}

	length := int64(utf8.RuneCountInString(candidate))
	for _, part := range parts {
		if part.MinLength != nil && length < *part.MinLength || part.MaxLength != nil && length > *part.MaxLength {
			return value
		}
		if part.Format != "" {
			format := v.renderFormats[part.Format]
			if format == nil || format.Validate(candidate) != nil {
				return value
			}
		}
	}
	return candidate
}
