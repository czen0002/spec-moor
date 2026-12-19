package oasdiff

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/specdiff"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oasdiff/oasdiff/checker"
	"github.com/oasdiff/oasdiff/diff"
)

// structuralChanges keeps checker findings paired with their report entries until sorting.
type structuralChanges struct {
	report                         *specdiff.Report
	anchors                        []string
	baseAnchors                    []string
	revisionAnchors                []string
	findingIndexes                 []int
	checkerFindings                checker.Changes
	baseNodes, revisionNodes       sourceNodes
	baseSecurity, revisionSecurity map[string][]string
}

func walkDiff(value reflect.Value, visit func(any)) {
	switch value.Kind() {
	case reflect.Pointer:
		if !value.IsNil() {
			visit(value.Interface())
			walkDiff(value.Elem(), visit)
		}
	case reflect.Struct:
		// The serialized diff tree excludes the parsed OpenAPI models and their reference cycles.
		for i := range value.NumField() {
			if name := diffFieldName(value.Type().Field(i)); name != "" && name != "-" {
				walkDiff(value.Field(i), visit)
			}
		}
	case reflect.Map:
		iter := value.MapRange()
		for iter.Next() {
			walkDiff(iter.Value(), visit)
		}
	case reflect.Slice:
		for i := range value.Len() {
			walkDiff(value.Index(i), visit)
		}
	}
}

func diffFieldName(field reflect.StructField) string {
	name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
	return name
}

func (changes structuralChanges) appendPath(paths *diff.PathsDiff, path string, item *diff.PathDiff) {
	pathChanges, serverChanges := changes, changes
	pathChanges.revisionAnchors = make([]string, 0, len(item.Revision.Operations()))
	serverChanges.revisionAnchors = []string{}
	for method, operation := range item.Revision.Operations() {
		revisionPath := revisionOperationPath(paths, paths.Revision, diff.Endpoint{Method: method, Path: path})
		anchor := contract.OperationAnchor(operation.OperationID, method, revisionPath)
		pathChanges.revisionAnchors = append(pathChanges.revisionAnchors, anchor)
		if affectedByPathServers(item.Revision, item.Base, method) {
			serverChanges.revisionAnchors = append(serverChanges.revisionAnchors, anchor)
		}
	}
	for method, operation := range item.Base.Operations() {
		anchor := contract.OperationAnchor(operation.OperationID, method, path)
		pathChanges.baseAnchors = append(pathChanges.baseAnchors, anchor)
		if affectedByPathServers(item.Base, item.Revision, method) {
			serverChanges.baseAnchors = append(serverChanges.baseAnchors, anchor)
		}
	}
	pathChanges.baseAnchors = sortedAnchors(pathChanges.baseAnchors)
	pathChanges.revisionAnchors = sortedAnchors(pathChanges.revisionAnchors)
	pathChanges.anchors = unionAnchors(pathChanges.baseAnchors, pathChanges.revisionAnchors)
	pathChanges.appendFieldChanges(item, "Path", item.Base.Origin, item.Revision.Origin)
	if servers := item.ServersDiff; servers != nil {
		serverChanges.baseAnchors = sortedAnchors(serverChanges.baseAnchors)
		serverChanges.revisionAnchors = sortedAnchors(serverChanges.revisionAnchors)
		serverChanges.anchors = unionAnchors(serverChanges.baseAnchors, serverChanges.revisionAnchors)
		serverChanges.appendCollectionChanges(reflect.ValueOf(servers), "path-servers", "Path servers",
			originFieldLocation(item.Base.Origin, "servers"), originFieldLocation(item.Revision.Origin, "servers"), nil)
	}
}

func (changes structuralChanges) appendContract(delta *diff.Diff, base, revision *openapi3.T) {
	changes.appendFieldChanges(delta, "Contract", base.Origin, revision.Origin)
	if info := delta.InfoDiff; info != nil && !info.Added && !info.Deleted {
		changes.appendFieldChanges(info, "Contract", base.Info.Origin, revision.Info.Origin)
	}
	if tags := delta.TagsDiff; tags != nil {
		for name, tag := range tags.Modified {
			changes.appendFieldChanges(tag, "Contract tag", base.Tags.Get(name).Origin, revision.Tags.Get(name).Origin)
		}
	}
	if servers := delta.ServersDiff; servers != nil {
		serverChanges := changes
		serverChanges.baseAnchors = contractServerInheritors(base)
		serverChanges.revisionAnchors = contractServerInheritors(revision)
		serverChanges.anchors = unionAnchors(serverChanges.baseAnchors, serverChanges.revisionAnchors)
		serverChanges.appendCollectionChanges(reflect.ValueOf(servers), "contract-servers", "Contract servers",
			originFieldLocation(base.Origin, "servers"), originFieldLocation(revision.Origin, "servers"),
			func(url string, server any) bool {
				serverChanges.appendFieldChanges(server, "Contract server", serverOrigin(base.Servers, url), serverOrigin(revision.Servers, url))
				return true
			})
	}
	if delta.ComponentsDiff != nil {
		changes.appendComponentChanges(delta.ComponentsDiff, base.Components, revision.Components)
	}
}

func (changes structuralChanges) appendComponentChanges(delta *diff.ComponentsDiff, base, revision *openapi3.Components) {
	if base == nil {
		base = &openapi3.Components{}
	}
	if revision == nil {
		revision = &openapi3.Components{}
	}
	// A resolved component can already have been reported by the Operation projection.
	changes.findingIndexes = make([]int, len(changes.report.Changes))
	for i := range changes.findingIndexes {
		changes.findingIndexes[i] = i
	}
	var projected specdiff.Report
	memberChanges := changes
	memberChanges.report, memberChanges.findingIndexes = &projected, nil
	projectMember := func(name string, delta any) bool {
		projected.Changes = projected.Changes[:0]
		if body, ok := delta.(*diff.RequestBodyDiff); ok && !body.Added && !body.Deleted {
			memberChanges.appendRequestBodyChanges(body, base.RequestBodies[name].Value, revision.RequestBodies[name].Value)
		}
		memberChanges.appendStructural(delta)
		for _, change := range projected.Changes {
			changes.add(change.Code, change.Summary, change.BaseLocation, change.RevisionLocation)
		}
		return len(projected.Changes) != 0
	}
	fields := reflect.ValueOf(delta).Elem()
	for i := range fields.NumField() {
		if field := fields.Field(i); !field.IsZero() {
			name := diffFieldName(fields.Type().Field(i))
			changes.appendCollectionChanges(field, "contract-component-"+name, "Contract component "+name,
				originFieldLocation(base.Origin, name), originFieldLocation(revision.Origin, name), projectMember)
		}
	}
}

func contractServerInheritors(spec *openapi3.T) []string {
	anchors := []string{}
	for path, item := range spec.Paths.Map() {
		if len(item.Servers) != 0 {
			continue
		}
		for method, operation := range item.Operations() {
			if inheritsServers(operation) {
				anchors = append(anchors, contract.OperationAnchor(operation.OperationID, method, path))
			}
		}
	}
	return sortedAnchors(anchors)
}

func inheritsServers(operation *openapi3.Operation) bool {
	return operation.Servers == nil || len(*operation.Servers) == 0
}

func affectedByPathServers(item, opposite *openapi3.PathItem, method string) bool {
	if len(item.Servers) == 0 {
		// An added or removed Path Item override affects the matching Operation on both sides.
		item = opposite
	}
	operation := item.GetOperation(method)
	return len(item.Servers) != 0 && operation != nil && inheritsServers(operation)
}

func serverOrigin(servers openapi3.Servers, url string) *openapi3.Origin {
	for _, server := range servers {
		if server.URL == url {
			return server.Origin
		}
	}
	return nil
}

func (changes structuralChanges) appendStructural(root any) {
	walkDiff(reflect.ValueOf(root), func(node any) {
		switch d := node.(type) {
		case *diff.MethodDiff:
			changes.appendFieldChanges(d, "Operation", d.Base.Origin, d.Revision.Origin)
			if body := d.RequestBodyDiff; body != nil && !body.Added && !body.Deleted {
				changes.appendRequestBodyChanges(body, d.Base.RequestBody.Value, d.Revision.RequestBody.Value)
			}
		case *diff.ResponseDiff:
			changes.appendFieldChanges(d, "Response", d.Base.Origin, d.Revision.Origin)
			changes.contentFields(d.ContentDiff, d.Base.Content, d.Revision.Content)
		case *diff.HeaderDiff:
			changes.appendFieldChanges(d, "Header", d.Base.Origin, d.Revision.Origin)
			changes.contentFields(d.ContentDiff, d.Base.Content, d.Revision.Content)
		case *diff.ParameterDiff:
			changes.appendFieldChanges(d, "Parameter", d.Base.Origin, d.Revision.Origin)
			changes.contentFields(d.ContentDiff, d.Base.Content, d.Revision.Content)
		case *diff.SchemaDiff:
			var base, revision *openapi3.Origin
			if d.Base != nil {
				base = d.Base.Origin
			}
			if d.Revision != nil {
				revision = d.Revision.Origin
			}
			if enum := d.EnumDiff; enum != nil {
				for _, value := range enum.Deleted {
					changes.enumValue(d.Base, revision, value, false)
				}
				for _, value := range enum.Added {
					changes.enumValue(d.Revision, base, value, true)
				}
			}
			changes.appendFieldChanges(d, "Schema", base, revision)
		}
	})
}

func (changes structuralChanges) appendRequestBodyChanges(body *diff.RequestBodyDiff, base, revision *openapi3.RequestBody) {
	changes.appendFieldChanges(body, "Request body", base.Origin, revision.Origin)
	changes.contentFields(body.ContentDiff, base.Content, revision.Content)
}

func (changes structuralChanges) contentFields(content *diff.ContentDiff, base, revision openapi3.Content) {
	if content == nil {
		return
	}
	for name, media := range content.MediaTypeModified {
		baseName := name
		if media.NameDiff != nil && media.NameDiff.NameDiff != nil {
			baseName = media.NameDiff.NameDiff.From.(string)
		}
		changes.appendFieldChanges(media, "Media type", base[baseName].Origin, revision[name].Origin)
	}
}

func (changes structuralChanges) appendFieldChanges(node any, kind string, base, revision *openapi3.Origin) {
	codePrefix := strings.ReplaceAll(strings.ToLower(kind), " ", "-") + "-"
	reportField := func(name string) {
		changes.add(codePrefix+name+"-changed", kind+" "+name+" changed",
			originFieldLocation(base, name), originFieldLocation(revision, name))
	}
	fields := reflect.ValueOf(node).Elem()
	for i := range fields.NumField() {
		name := diffFieldName(fields.Type().Field(i))
		field := fields.Field(i)
		if name == "" || name == "-" || field.IsZero() {
			continue
		}
		switch d := field.Interface().(type) {
		case *diff.ExtensionsDiff:
			for _, key := range d.Added {
				reportField(key)
			}
			for _, key := range d.Deleted {
				reportField(key)
			}
			for key := range d.Modified {
				reportField(key)
			}
		case *diff.SchemasDiff:
			for _, key := range d.Added {
				location := schemaMemberLocation(d.Revision[key], revision, name)
				changes.add(codePrefix+name+"-added", fmt.Sprintf("%s %s member %q added", kind, name, key), nil, location)
			}
			for _, key := range d.Deleted {
				location := schemaMemberLocation(d.Base[key], base, name)
				changes.add(codePrefix+name+"-removed", fmt.Sprintf("%s %s member %q removed", kind, name, key), location, nil)
			}
		case *diff.SubschemasDiff:
			before, after := originFieldLocation(base, name), originFieldLocation(revision, name)
			for _, member := range d.Added {
				location := changes.revisionNodes.sequenceItem(after, member.Index)
				changes.add(codePrefix+name+"-added", fmt.Sprintf("%s %s %s added", kind, name, member), nil, location)
			}
			for _, member := range d.Deleted {
				location := changes.baseNodes.sequenceItem(before, member.Index)
				changes.add(codePrefix+name+"-removed", fmt.Sprintf("%s %s %s removed", kind, name, member), location, nil)
			}
		case *diff.ValueDiff, *diff.StringsDiff, *diff.ExternalDocsDiff, *diff.DiscriminatorDiff, *diff.ContactDiff, *diff.LicenseDiff:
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
			case "operationID":
				name = "operationId"
			case "openAPI":
				name = "openapi"
			case "ref":
				name = "$ref"
			}
			reportField(name)
		case *diff.InfoDiff:
			if d.Added || d.Deleted {
				reportField(name)
			}
		case *diff.PathsDiff, *diff.OperationsDiff, *diff.EndpointsDiff, *diff.ComponentsDiff:
			// Operations and their resolved references are projected separately.
		case *diff.SecurityRequirementsDiff:
			if _, root := node.(*diff.Diff); root {
				reportField(name)
			}
		case *diff.EnumDiff, *diff.ParametersDiffByLocation:
			// Enum findings use typed values. Parameter deltas are grouped by location.
		case *diff.SchemaDiff:
			if d.SchemaAdded || d.SchemaDeleted {
				reportField(name)
			}
		case *diff.ServersDiff:
			switch node.(type) {
			case *diff.Diff, *diff.PathDiff:
				// Shared servers are reported with their inheriting Operations.
			default:
				changes.appendCollectionChanges(field, codePrefix+name, kind+" "+name,
					originFieldLocation(base, name), originFieldLocation(revision, name), nil)
			}
		default:
			before, after := originFieldLocation(base, name), originFieldLocation(revision, name)
			changes.appendCollectionChanges(field, codePrefix+name, kind+" "+name, before, after, nil)
		}
	}
}

// Collection diffs expose the changed members under the same serialized keys.
func (changes structuralChanges) appendCollectionChanges(field reflect.Value, code, summary string, before, after *specdiff.SourceLocation, projectMember func(string, any) bool) {
	if d, ok := field.Interface().(*diff.RequiredPropertiesDiff); ok {
		field = reflect.ValueOf(&d.StringsDiff)
	}
	if field.Kind() != reflect.Pointer || field.Elem().Kind() != reflect.Struct {
		return
	}
	var memberKey string
	switch field.Interface().(type) {
	case *diff.TagsDiff:
		memberKey = "name"
	case *diff.ServersDiff:
		memberKey = "url"
	}
	collection := field.Elem()
	_, securitySchemes := field.Interface().(*diff.SecuritySchemesDiff)
	for i := range collection.NumField() {
		var action string
		switch diffFieldName(collection.Type().Field(i)) {
		case "added":
			action = "added"
		case "deleted":
			action = "removed"
		case "modified":
			if memberKey == "name" && len(changes.revisionAnchors) == 0 {
				continue // The Contract projection reports fields of modified tags.
			}
			if projectMember == nil {
				switch field.Interface().(type) {
				case *diff.ResponsesDiff, *diff.ContentDiff, *diff.HeadersDiff:
					continue // The visitor already reports changes inside these members.
				}
			}
			action = "changed"
		default:
			continue
		}
		for _, key := range namedMembers(collection.Field(i)) {
			if action == "changed" && projectMember != nil &&
				projectMember(key, collection.Field(i).MapIndex(reflect.ValueOf(key)).Interface()) {
				continue
			}
			var oldMember, newMember *specdiff.SourceLocation
			if action != "added" {
				oldMember = changes.baseNodes.member(before, key, memberKey)
			}
			if action != "removed" {
				newMember = changes.revisionNodes.member(after, key, memberKey)
			}
			memberChanges := changes
			if securitySchemes {
				memberChanges.baseAnchors = changes.baseSecurity[key]
				memberChanges.revisionAnchors = changes.revisionSecurity[key]
				memberChanges.anchors = unionAnchors(memberChanges.baseAnchors, memberChanges.revisionAnchors)
			}
			memberChanges.add(code+"-"+action, fmt.Sprintf("%s member %q %s", summary, key, action), oldMember, newMember)
		}
	}
}

func namedMembers(values reflect.Value) []string {
	var names []string
	switch {
	case values.Kind() == reflect.Map && values.Type().Key().Kind() == reflect.String:
		iter := values.MapRange()
		for iter.Next() {
			names = append(names, iter.Key().String())
		}
	case values.Kind() == reflect.Slice && values.Type().Elem().Kind() == reflect.String:
		for i := range values.Len() {
			names = append(names, values.Index(i).String())
		}
	}
	return names
}

func schemaMemberLocation(ref *openapi3.SchemaRef, parent *openapi3.Origin, field string) *specdiff.SourceLocation {
	if ref != nil {
		if location := originLocation(ref.Origin); location != nil {
			return location
		}
	}
	return originFieldLocation(parent, field)
}

func (changes structuralChanges) add(code, summary string, before, after *specdiff.SourceLocation) {
	if before == nil && after == nil {
		return
	}
	for _, i := range changes.findingIndexes {
		finding := changes.report.Changes[i]
		if (before != nil && compareLocations(before, finding.BaseLocation) == 0) ||
			(after != nil && compareLocations(after, finding.RevisionLocation) == 0) {
			return
		}
	}
	changes.appendRow(code, summary, before, after)
}

func (changes structuralChanges) appendRow(code, summary string, before, after *specdiff.SourceLocation) {
	changes.report.Changes = append(changes.report.Changes, specdiff.Change{
		Code: code, Summary: summary, OperationAnchors: changes.anchors,
		BaseOperationAnchors: changes.baseAnchors, RevisionOperationAnchors: changes.revisionAnchors,
		BaseLocation: before, RevisionLocation: after,
	})
}

func (changes structuralChanges) enumValue(changed *openapi3.Schema, other *openapi3.Origin, value any, added bool) {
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
		for i, member := range changed.Enum {
			if i < len(items) && reflect.DeepEqual(member, value) {
				item := items[i]
				loc = sourceLocation(item.File, item.Line, item.Column)
				break
			}
		}
	}
	opposite := originFieldLocation(other, "enum")
	action := "removed"
	if added {
		action = "added"
	}
	covered := false
	for _, i := range changes.findingIndexes {
		finding := &changes.report.Changes[i]
		source, counterpart := &finding.BaseLocation, &finding.RevisionLocation
		original := changes.checkerFindings[i].GetBaseSource()
		if added {
			source, counterpart = counterpart, source
			original = changes.checkerFindings[i].GetRevisionSource()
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
		args := changes.checkerFindings[i].GetArgs()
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
		changes.appendRow("schema-enum-value-"+action, fmt.Sprintf("Schema enum value %q %s", name, action), before, after)
	}
}
