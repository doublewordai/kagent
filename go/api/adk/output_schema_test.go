package adk

import (
	"testing"

	"google.golang.org/genai"
)

func TestParseOutputSchemaProjectsDraft7Structure(t *testing.T) {
	schema, err := ParseOutputSchema([]byte(`{
		"type": "object",
		"title": "usage_report",
		"required": ["schema_version", "confident", "warning", "metrics"],
		"properties": {
			"schema_version": {"const": 1},
			"confident": {"type": "boolean"},
			"warning": {"type": ["string", "null"], "maxLength": 300},
			"metrics": {
				"type": "array",
				"items": {"$ref": "#/definitions/metric"}
			}
		},
		"definitions": {
			"metric": {
				"oneOf": [
					{"type": "number", "minimum": 0},
					{"type": "null"}
				]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseOutputSchema() error = %v", err)
	}

	if schema.Type != genai.TypeObject {
		t.Fatalf("root type = %q, want %q", schema.Type, genai.TypeObject)
	}
	if schema.Title != "usage_report" {
		t.Errorf("title = %q, want usage_report", schema.Title)
	}
	if len(schema.Required) != 4 || schema.Required[2] != "warning" {
		t.Errorf("required = %#v, want schema_version, confident, warning, metrics", schema.Required)
	}
	if got := schema.Properties["schema_version"].Type; got != genai.TypeInteger {
		t.Errorf("schema_version type = %q, want %q inferred from const", got, genai.TypeInteger)
	}
	if got := schema.Properties["confident"].Type; got != genai.TypeBoolean {
		t.Errorf("confident type = %q, want %q", got, genai.TypeBoolean)
	}
	warning := schema.Properties["warning"]
	if len(warning.AnyOf) != 2 || warning.AnyOf[0].Type != genai.TypeString || warning.AnyOf[1].Type != genai.TypeNULL {
		t.Errorf("warning anyOf = %#v, want STRING and NULL", warning.AnyOf)
	}
	if warning.AnyOf[0].MaxLength == nil || *warning.AnyOf[0].MaxLength != 300 {
		t.Errorf("warning string maxLength = %v, want 300", warning.AnyOf[0].MaxLength)
	}
	metric := schema.Properties["metrics"].Items
	if metric == nil || len(metric.AnyOf) != 2 {
		t.Fatalf("metrics item = %#v, want resolved oneOf", metric)
	}
	if metric.AnyOf[0].Type != genai.TypeNumber || metric.AnyOf[0].Minimum == nil || *metric.AnyOf[0].Minimum != 0 {
		t.Errorf("number metric = %#v, want non-negative NUMBER", metric.AnyOf[0])
	}
}

func TestParseOutputSchemaRejectsInvalidContracts(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "malformed JSON", raw: `{"type":`},
		{name: "non-object root", raw: `{"type":"array","items":{"type":"string"}}`},
		{name: "missing local ref", raw: `{"type":"object","properties":{"x":{"$ref":"#/definitions/missing"}}}`},
		{name: "remote ref", raw: `{"type":"object","properties":{"x":{"$ref":"https://example.com/schema"}}}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseOutputSchema([]byte(tt.raw)); err == nil {
				t.Fatal("ParseOutputSchema() error = nil, want error")
			}
		})
	}
}
