package oasdiff

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/czen/specmoor/internal/specdiff"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/checker"
	"github.com/oasdiff/oasdiff/diff"
)

func walkSchemaDiffs(value reflect.Value, visit func(*diff.SchemaDiff)) {
	switch value.Kind() {
	case reflect.Pointer:
		if !value.IsNil() {
			if schema, ok := value.Interface().(*diff.SchemaDiff); ok {
				visit(schema)
			}
			walkSchemaDiffs(value.Elem(), visit)
		}
	case reflect.Struct:
		// The serialized diff tree excludes the parsed OpenAPI models and their reference cycles.
		for i := range value.NumField() {
			name, _, _ := strings.Cut(value.Type().Field(i).Tag.Get("json"), ",")
			if name != "" && name != "-" {
				walkSchemaDiffs(value.Field(i), visit)
			}
		}
	case reflect.Map:
		iter := value.MapRange()
		for iter.Next() {
			walkSchemaDiffs(iter.Value(), visit)
		}
	case reflect.Slice:
		for i := range value.Len() {
			walkSchemaDiffs(value.Index(i), visit)
		}
	}
}

func appendSchemaChanges(report *specdiff.Report, tree any, anchors []string, findings []int, raw checker.Changes) {
	walkSchemaDiffs(reflect.ValueOf(tree), func(schema *diff.SchemaDiff) {
		var base, revision *openapi3.Origin
		if schema.Base != nil {
			base = schema.Base.Origin
		}
		if schema.Revision != nil {
			revision = schema.Revision.Origin
		}
		if enum := schema.EnumDiff; enum != nil {
			for _, value := range enum.Deleted {
				reportEnumValue(report, findings, raw, anchors, schema.Base, revision, value, false)
			}
			for _, value := range enum.Added {
				reportEnumValue(report, findings, raw, anchors, schema.Revision, base, value, true)
			}
		}
		reportField := func(name string) {
			before, after := originFieldLocation(base, name), originFieldLocation(revision, name)
			if before == nil && after == nil {
				return
			}
			covered := false
			for _, i := range findings {
				finding := report.Changes[i]
				if (before != nil && compareLocations(before, finding.BaseLocation) == 0) ||
					(after != nil && compareLocations(after, finding.RevisionLocation) == 0) {
					covered = true
					break
				}
			}
			if !covered {
				report.Changes = append(report.Changes, specdiff.Change{
					Code: "schema-" + name + "-changed", Summary: "Schema " + name + " changed",
					OperationAnchors: anchors, BaseLocation: before, RevisionLocation: after,
				})
			}
		}
		if extensions := schema.ExtensionsDiff; extensions != nil {
			for _, name := range extensions.Added {
				reportField(name)
			}
			for _, name := range extensions.Deleted {
				reportField(name)
			}
			for name := range extensions.Modified {
				reportField(name)
			}
		}
		fields := reflect.ValueOf(schema).Elem()
		for i := range fields.NumField() {
			field := fields.Field(i)
			if !field.CanInterface() || field.IsZero() {
				continue
			}
			switch field.Interface().(type) {
			case *diff.ValueDiff, *diff.StringsDiff, *diff.ExternalDocsDiff, *diff.DiscriminatorDiff:
			default:
				continue
			}
			name, _, _ := strings.Cut(fields.Type().Field(i).Tag.Get("json"), ",")
			switch name {
			case "min":
				name = "minimum"
			case "max":
				name = "maximum"
			case "exclusiveMin":
				name = "exclusiveMinimum"
			case "exclusiveMax":
				name = "exclusiveMaximum"
			case "minProps":
				name = "minProperties"
			case "maxProps":
				name = "maxProperties"
			case "additionalPropertiesAllowed":
				name = "additionalProperties"
			case "unevaluatedItemsAllowed":
				name = "unevaluatedItems"
			case "unevaluatedPropertiesAllowed":
				name = "unevaluatedProperties"
			case "XML":
				name = "xml"
			case "discriminatorDiff":
				name = "discriminator"
			}
			reportField(name)
		}
	})
}

func reportEnumValue(report *specdiff.Report, findings []int, raw checker.Changes, anchors []string, changed *openapi3.Schema, other *openapi3.Origin, value any, added bool) {
	name := fmt.Sprint(value)
	field := originFieldLocation(changed.Origin, "enum")
	loc := field
	var checkerLoc *specdiff.SourceLocation
	if changed.Origin != nil {
		items := changed.Origin.Sequences["enum"]
		for _, item := range items {
			if item.Name == name {
				checkerLoc = sourceLocation(item.File, item.Line, item.Column)
				break
			}
		}
		// Kin-openapi records scalar sequence origins in order and skips collections.
		if len(items) == len(changed.Enum) {
			for i, member := range changed.Enum {
				if reflect.DeepEqual(member, value) {
					item := items[i]
					loc = sourceLocation(item.File, item.Line, item.Column)
					break
				}
			}
		}
	}
	opposite := originFieldLocation(other, "enum")
	action := "removed"
	if added {
		action = "added"
	}
	covered := false
	for _, i := range findings {
		finding := &report.Changes[i]
		source, counterpart := &finding.BaseLocation, &finding.RevisionLocation
		original := raw[i].GetBaseSource()
		if added {
			source, counterpart = counterpart, source
			original = raw[i].GetRevisionSource()
		}
		if field != nil && compareLocations(field, *source) == 0 && opposite == nil &&
			(strings.HasSuffix(finding.Code, "-became-enum") || strings.HasSuffix(finding.Code, "-became-not-enum")) {
			covered = true
		}
		if checkerLoc == nil || compareLocations(checkerLoc, checkerLocation(original)) != 0 || !strings.HasSuffix(finding.Code, "-enum-value-"+action) {
			continue
		}
		arg := 0
		if finding.Code == checker.ResponseMediaTypeEnumValueRemovedId {
			arg = 1
		}
		args := raw[i].GetArgs()
		if arg < len(args) && reflect.DeepEqual(args[arg], value) {
			*source = loc
			if *counterpart == nil {
				*counterpart = opposite
			}
			covered = true
		}
	}
	if !covered {
		before, after := loc, opposite
		if added {
			before, after = after, before
		}
		report.Changes = append(report.Changes, specdiff.Change{
			Code: "schema-enum-value-" + action, Summary: fmt.Sprintf("Schema enum value %q %s", name, action),
			OperationAnchors: anchors, BaseLocation: before, RevisionLocation: after,
		})
	}
}
