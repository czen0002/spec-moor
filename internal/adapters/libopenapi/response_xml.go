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

// The generic XML decoder drops attributes. Preserve its element mapping and
// also project declared attributes onto their Contract property names.
func (element responseXMLElement) value(schema *base.Schema) any {
	object := make(map[string]any)
	for _, child := range element.Children {
		name := child.XMLName.Local
		var property *base.Schema
		if schema != nil && schema.Properties != nil {
			property = schema.Properties.GetOrZero(name).Schema()
		}
		item := property
		if property != nil && property.Items != nil && property.Items.IsA() && property.Items.A != nil {
			item = property.Items.A.Schema()
		}
		value := child.value(item)
		switch previous, exists := object[name]; {
		case exists:
			if values, ok := previous.([]any); ok {
				object[name] = append(values, value)
			} else {
				object[name] = []any{previous, value}
			}
		case property != nil && slices.Contains(property.Type, "array"):
			object[name] = []any{value}
		default:
			object[name] = value
		}
	}
	if schema != nil && len(element.Attributes) != 0 {
		for name, proxy := range schema.Properties.FromOldest() {
			property := proxy.Schema()
			if property == nil || property.XML == nil || !property.XML.Attribute {
				continue
			}
			xmlName := property.XML.Name
			if xmlName == "" {
				xmlName = name
			}
			for _, attribute := range element.Attributes {
				if attribute.Name.Local == xmlName && attribute.Name.Space == property.XML.Namespace {
					object[name] = responseXMLScalar(attribute.Value, property)
					break
				}
			}
		}
	}
	text := strings.TrimSpace(element.Text)
	if len(object) != 0 || text == "" && schema != nil && slices.Equal(schema.Type, []string{"object"}) {
		return object
	}
	return responseXMLScalar(text, schema)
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
