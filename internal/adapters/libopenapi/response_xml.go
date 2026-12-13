package libopenapi

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/pb33f/libopenapi-validator/content"
	"github.com/pb33f/libopenapi/datamodel/high/base"
)

type responseXMLElement struct {
	XMLName    xml.Name
	Text       string               `xml:",chardata"`
	Attributes []xml.Attr           `xml:",any,attr"`
	Children   []responseXMLElement `xml:",any"`
}

type responseXMLProperty struct {
	name    string
	schema  *base.Schema // The value schema, or the item schema for an array.
	array   bool
	wrapped bool
}

type responseXMLProperties struct {
	object     bool
	names      map[string]bool
	elements   map[xml.Name]responseXMLProperty
	attributes map[xml.Name]responseXMLProperty
}

func declaredResponseXMLProperties(schema *base.Schema) responseXMLProperties {
	if schema == nil {
		return responseXMLProperties{}
	}
	properties := responseXMLProperties{
		names:      make(map[string]bool),
		elements:   make(map[xml.Name]responseXMLProperty),
		attributes: make(map[xml.Name]responseXMLProperty),
	}
	seen := make(map[*base.Schema]bool)
	var collect func(*base.Schema)
	collect = func(member *base.Schema) {
		if member == nil || seen[member] {
			return
		}
		seen[member] = true
		properties.object = properties.object || slices.Equal(member.Type, []string{"object"})
		for name, proxy := range member.Properties.FromOldest() {
			properties.add(name, proxy.Schema())
		}
		// Discover wire names before the decoded object can be tested against each branch.
		for _, branches := range [][]*base.SchemaProxy{member.AllOf, member.OneOf, member.AnyOf} {
			for _, branch := range branches {
				collect(branch.Schema())
			}
		}
	}
	collect(schema)
	return properties
}

func (properties responseXMLProperties) add(name string, property *base.Schema) {
	if property == nil {
		return
	}
	properties.names[name] = true
	wireName := responseXMLWireName(name, property)
	target := properties.elements
	if property.XML != nil && property.XML.Attribute {
		target = properties.attributes
	}
	field := responseXMLProperty{name: name, schema: property}
	if slices.Contains(property.Type, "array") {
		field.array = true
		field.wrapped = property.XML != nil && property.XML.Wrapped
		field.schema = nil
		if property.Items != nil && property.Items.IsA() {
			field.schema = property.Items.A.Schema()
		}
		if !field.wrapped {
			wireName = responseXMLWireName(name, field.schema)
		}
	}
	if _, exists := target[wireName]; !exists {
		target[wireName] = field
	}
}

func responseXMLWireName(name string, schema *base.Schema) xml.Name {
	wireName := xml.Name{Local: name}
	if schema != nil && schema.XML != nil {
		if schema.XML.Name != "" {
			wireName.Local = schema.XML.Name
		}
		wireName.Space = schema.XML.Namespace
	}
	return wireName
}

// Project serialized element and attribute names onto their Contract properties.
func (element responseXMLElement) value(schema *base.Schema) any {
	object := make(map[string]any)
	properties := declaredResponseXMLProperties(schema)
	for _, child := range element.Children {
		name := child.XMLName.Local
		field, matched := properties.elements[child.XMLName]
		if !matched {
			field, matched = properties.elements[xml.Name{Local: name}]
		}
		if matched {
			name = field.name
		} else if properties.names[name] {
			// This spelling would project an element onto a property that
			// declares a different name, namespace or XML node kind.
			continue
		}
		var value any
		if field.wrapped {
			value = child.arrayValue(field.schema)
		} else {
			value = child.value(field.schema)
		}
		switch previous, exists := object[name]; {
		case exists:
			if values, ok := previous.([]any); ok {
				object[name] = append(values, value)
			} else {
				object[name] = []any{previous, value}
			}
		case field.array && !field.wrapped:
			object[name] = []any{value}
		default:
			object[name] = value
		}
	}
	for _, attribute := range element.Attributes {
		if field, found := properties.attributes[attribute.Name]; found {
			object[field.name] = responseXMLScalar(attribute.Value, field.schema)
		}
	}
	text := strings.TrimSpace(element.Text)
	if len(object) != 0 || text == "" && properties.object {
		return object
	}
	return responseXMLScalar(text, schema)
}

func (element responseXMLElement) arrayValue(item *base.Schema) any {
	if strings.TrimSpace(element.Text) != "" {
		return element.value(nil)
	}
	name := responseXMLWireName(element.XMLName.Local, item)
	values := make([]any, 0, len(element.Children))
	for _, child := range element.Children {
		if name.Local != child.XMLName.Local || name.Space != "" && name.Space != child.XMLName.Space {
			// Keep an unexpected element visible to schema validation.
			return element.value(nil)
		}
		values = append(values, child.value(item))
	}
	return values
}

func responseXMLScalar(value string, schema *base.Schema) any {
	if schema == nil || len(schema.Type) == 0 {
		return value
	}
	return content.ParseScalar(value, schema.Type[0])
}

// Check the entire document, including the envelope. Without a schema, only
// syntax matters and the root can be skipped without allocating a tree.
func readResponseXML(body []byte, root *responseXMLElement) bool {
	body = bytes.TrimPrefix(body, []byte("\ufeff"))
	decoder := xml.NewDecoder(bytes.NewReader(body))
	var haveRoot bool
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if err != nil {
			return haveRoot && errors.Is(err, io.EOF)
		}
		switch token := token.(type) {
		case xml.StartElement:
			if haveRoot {
				return false
			}
			if root == nil {
				err = decoder.Skip()
			} else {
				err = decoder.DecodeElement(root, &token)
			}
			if err != nil {
				return false
			}
			haveRoot = true
		case xml.CharData:
			// Inspect the original bytes so a character reference or CDATA
			// outside the root cannot masquerade as document whitespace.
			if len(bytes.Trim(body[start:decoder.InputOffset()], " \t\r\n")) != 0 {
				return false
			}
		case xml.Directive:
			if haveRoot {
				return false
			}
		case xml.ProcInst:
			if strings.EqualFold(token.Target, "xml") && (start != 0 || token.Target != "xml") {
				return false
			}
		}
	}
}
