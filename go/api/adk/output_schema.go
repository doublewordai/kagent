package adk

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"google.golang.org/genai"
)

// ParseOutputSchema projects the structural subset of a JSON Schema document
// supported by Google ADK into genai.Schema. Local definitions references and
// JSON Schema null unions are resolved so callers can keep one validation
// schema for both generation and post-generation validation.
func ParseOutputSchema(raw []byte) (*genai.Schema, error) {
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("invalid JSON schema: %w", err)
	}
	if document == nil {
		return nil, fmt.Errorf("output schema must be a JSON object")
	}

	schema, err := projectOutputSchema(document, document, map[string]bool{})
	if err != nil {
		return nil, err
	}
	if schema.Type != genai.TypeObject {
		return nil, fmt.Errorf("output schema root type must be object")
	}
	return schema, nil
}

func projectOutputSchema(document, node map[string]any, resolving map[string]bool) (*genai.Schema, error) {
	if ref, ok := node["$ref"].(string); ok {
		if resolving[ref] {
			return nil, fmt.Errorf("output schema contains circular reference %q", ref)
		}
		resolved, err := resolveLocalSchemaRef(document, ref)
		if err != nil {
			return nil, err
		}
		resolving[ref] = true
		defer delete(resolving, ref)
		return projectOutputSchema(document, resolved, resolving)
	}

	if types, ok := node["type"].([]any); ok {
		union := &genai.Schema{}
		for _, rawType := range types {
			typeName, ok := rawType.(string)
			if !ok {
				return nil, fmt.Errorf("output schema type union must contain strings")
			}
			branch := cloneSchemaNode(node)
			branch["type"] = typeName
			projected, err := projectOutputSchema(document, branch, resolving)
			if err != nil {
				return nil, err
			}
			union.AnyOf = append(union.AnyOf, projected)
		}
		return union, nil
	}

	schema := &genai.Schema{
		Title:       stringValue(node, "title"),
		Description: stringValue(node, "description"),
		Format:      stringValue(node, "format"),
		Pattern:     stringValue(node, "pattern"),
	}

	if rawType, ok := node["type"].(string); ok {
		typeValue, err := outputSchemaType(rawType)
		if err != nil {
			return nil, err
		}
		schema.Type = typeValue
	} else if constValue, ok := node["const"]; ok {
		schema.Type = outputSchemaConstType(constValue)
	}
	if nullable, ok := node["nullable"].(bool); ok {
		schema.Nullable = &nullable
	}
	if enumValues, ok := node["enum"].([]any); ok {
		for _, value := range enumValues {
			text, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("output schema enums must contain strings")
			}
			schema.Enum = append(schema.Enum, text)
		}
	}

	var err error
	if schema.MinLength, err = int64Pointer(node, "minLength"); err != nil {
		return nil, err
	}
	if schema.MaxLength, err = int64Pointer(node, "maxLength"); err != nil {
		return nil, err
	}
	if schema.MinItems, err = int64Pointer(node, "minItems"); err != nil {
		return nil, err
	}
	if schema.MaxItems, err = int64Pointer(node, "maxItems"); err != nil {
		return nil, err
	}
	if schema.MinProperties, err = int64Pointer(node, "minProperties"); err != nil {
		return nil, err
	}
	if schema.MaxProperties, err = int64Pointer(node, "maxProperties"); err != nil {
		return nil, err
	}
	schema.Minimum = float64Pointer(node, "minimum")
	schema.Maximum = float64Pointer(node, "maximum")

	if required, ok := node["required"].([]any); ok {
		for _, value := range required {
			name, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("output schema required entries must be strings")
			}
			schema.Required = append(schema.Required, name)
		}
	}

	if properties, ok := node["properties"].(map[string]any); ok {
		schema.Properties = make(map[string]*genai.Schema, len(properties))
		for name, rawProperty := range properties {
			property, ok := rawProperty.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("output schema property %q must be an object", name)
			}
			projected, err := projectOutputSchema(document, property, resolving)
			if err != nil {
				return nil, fmt.Errorf("output schema property %q: %w", name, err)
			}
			schema.Properties[name] = projected
		}
	}

	if rawItems, ok := node["items"]; ok {
		items, ok := rawItems.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("output schema items must be an object")
		}
		schema.Items, err = projectOutputSchema(document, items, resolving)
		if err != nil {
			return nil, fmt.Errorf("output schema items: %w", err)
		}
	}

	unionKey := "anyOf"
	union, ok := node[unionKey].([]any)
	if !ok {
		unionKey = "oneOf"
		union, ok = node[unionKey].([]any)
	}
	if ok {
		for i, rawBranch := range union {
			branch, ok := rawBranch.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("output schema %s branch %d must be an object", unionKey, i)
			}
			projected, err := projectOutputSchema(document, branch, resolving)
			if err != nil {
				return nil, fmt.Errorf("output schema %s branch %d: %w", unionKey, i, err)
			}
			schema.AnyOf = append(schema.AnyOf, projected)
		}
	}

	return schema, nil
}

func resolveLocalSchemaRef(document map[string]any, ref string) (map[string]any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("output schema reference %q must be local", ref)
	}
	var current any = document
	for _, token := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		object, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("output schema reference %q does not resolve to an object", ref)
		}
		current, ok = object[token]
		if !ok {
			return nil, fmt.Errorf("output schema reference %q was not found", ref)
		}
	}
	resolved, ok := current.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("output schema reference %q does not resolve to an object", ref)
	}
	return resolved, nil
}

func outputSchemaType(value string) (genai.Type, error) {
	switch strings.ToLower(value) {
	case "object":
		return genai.TypeObject, nil
	case "array":
		return genai.TypeArray, nil
	case "string":
		return genai.TypeString, nil
	case "number":
		return genai.TypeNumber, nil
	case "integer":
		return genai.TypeInteger, nil
	case "boolean":
		return genai.TypeBoolean, nil
	case "null":
		return genai.TypeNULL, nil
	default:
		return genai.TypeUnspecified, fmt.Errorf("unsupported output schema type %q", value)
	}
}

func outputSchemaConstType(value any) genai.Type {
	switch typed := value.(type) {
	case string:
		return genai.TypeString
	case bool:
		return genai.TypeBoolean
	case float64:
		if math.Trunc(typed) == typed {
			return genai.TypeInteger
		}
		return genai.TypeNumber
	case nil:
		return genai.TypeNULL
	default:
		return genai.TypeUnspecified
	}
}

func cloneSchemaNode(node map[string]any) map[string]any {
	clone := make(map[string]any, len(node))
	for key, value := range node {
		clone[key] = value
	}
	return clone
}

func stringValue(node map[string]any, key string) string {
	value, _ := node[key].(string)
	return value
}

func int64Pointer(node map[string]any, key string) (*int64, error) {
	value, ok := node[key]
	if !ok {
		return nil, nil
	}
	number, ok := value.(float64)
	if !ok || math.Trunc(number) != number {
		return nil, fmt.Errorf("output schema %s must be an integer", key)
	}
	converted := int64(number)
	return &converted, nil
}

func float64Pointer(node map[string]any, key string) *float64 {
	value, ok := node[key].(float64)
	if !ok {
		return nil
	}
	return &value
}
