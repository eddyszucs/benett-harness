package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateArgs(t *testing.T) {
	stringProp := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{"type": "string"},
		},
		"required": []string{"path"},
	}

	tests := []struct {
		name    string
		schema  map[string]any
		args    map[string]any
		wantErr string
	}{
		{
			name:   "empty schema is a no-op",
			schema: map[string]any{},
			args:   map[string]any{"anything": 1},
		},
		{
			name:   "nil schema is a no-op",
			schema: nil,
			args:   map[string]any{"anything": 1},
		},
		{
			name:    "missing required argument",
			schema:  stringProp,
			args:    map[string]any{},
			wantErr: `missing required argument "path"`,
		},
		{
			name:    "nil args with required",
			schema:  stringProp,
			args:    nil,
			wantErr: `missing required argument "path"`,
		},
		{
			name:   "required present",
			schema: stringProp,
			args:   map[string]any{"path": "a.txt"},
		},
		{
			name:    "missing required reported in declared order",
			schema:  map[string]any{"type": "object", "required": []string{"beta", "alpha"}},
			args:    map[string]any{},
			wantErr: `missing required argument "beta"`,
		},
		{
			name:   "required decoded from JSON as []any",
			schema: map[string]any{"type": "object", "required": []any{"path"}},
			args:   map[string]any{},
			// handled below: wants an error; see wantErr
			wantErr: `missing required argument "path"`,
		},
		{
			name:    "string property with number",
			schema:  stringProp,
			args:    map[string]any{"path": float64(3)},
			wantErr: `path: expected a string, got number`,
		},
		{
			name:    "required string property with null",
			schema:  stringProp,
			args:    map[string]any{"path": nil},
			wantErr: `path: expected a string, got null`,
		},
		{
			name: "optional string property with null is treated as absent",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}},
			},
			args: map[string]any{"path": nil},
		},
		{
			name: "optional property with null skips enum and nested checks",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"mode": map[string]any{"type": "string", "enum": []string{"a", "b"}},
					"cfg": map[string]any{
						"type":       "object",
						"properties": map[string]any{"n": map[string]any{"type": "integer"}},
					},
				},
			},
			args: map[string]any{"mode": nil, "cfg": nil},
		},
		{
			name: "number accepts float64",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "number"}},
			},
			args: map[string]any{"n": float64(1.5)},
		},
		{
			name: "number accepts int and int64",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "number"}},
			},
			args: map[string]any{"n": int(2)},
		},
		{
			name: "number accepts json.Number",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "number"}},
			},
			args: map[string]any{"n": json.Number("2.5")},
		},
		{
			name: "number rejects string",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "number"}},
			},
			args:    map[string]any{"n": "5"},
			wantErr: `n: expected a number, got string`,
		},
		{
			name: "integer accepts integral float64",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "integer"}},
			},
			args: map[string]any{"n": float64(3)},
		},
		{
			name: "integer accepts int64",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "integer"}},
			},
			args: map[string]any{"n": int64(3)},
		},
		{
			name: "integer accepts integral json.Number",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "integer"}},
			},
			args: map[string]any{"n": json.Number("3")},
		},
		{
			name: "integer rejects fractional float64",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "integer"}},
			},
			args:    map[string]any{"n": float64(1.5)},
			wantErr: `n: expected an integer, got number`,
		},
		{
			name: "integer rejects fractional json.Number",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "integer"}},
			},
			args:    map[string]any{"n": json.Number("1.5")},
			wantErr: `n: expected an integer, got number`,
		},
		{
			name: "boolean accepts bool",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"b": map[string]any{"type": "boolean"}},
			},
			args: map[string]any{"b": true},
		},
		{
			name: "boolean accepts string true and false",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"t": map[string]any{"type": "boolean"},
					"f": map[string]any{"type": "boolean"},
				},
			},
			args: map[string]any{"t": "true", "f": "false"},
		},
		{
			name: "boolean rejects a string that is not a bool",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"b": map[string]any{"type": "boolean"}},
			},
			args:    map[string]any{"b": "yes"},
			wantErr: `b: expected a boolean, got string`,
		},
		{
			name: "array accepts []any",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"a": map[string]any{"type": "array"}},
			},
			args: map[string]any{"a": []any{"x"}},
		},
		{
			name: "array rejects string",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"a": map[string]any{"type": "array"}},
			},
			args:    map[string]any{"a": "x"},
			wantErr: `a: expected an array, got string`,
		},
		{
			name: "object accepts map",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"o": map[string]any{"type": "object"}},
			},
			args: map[string]any{"o": map[string]any{"k": "v"}},
		},
		{
			name: "object rejects array",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"o": map[string]any{"type": "object"}},
			},
			args:    map[string]any{"o": []any{}},
			wantErr: `o: expected an object, got array`,
		},
		{
			name: "enum accepts allowed value",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"files", "content"}}},
			},
			args: map[string]any{"mode": "content"},
		},
		{
			name: "enum rejects unknown value",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"files", "content"}}},
			},
			args:    map[string]any{"mode": "x"},
			wantErr: `mode: value "x" is not one of ["files" "content"]`,
		},
		{
			name: "enum compares numbers as float64",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"enum": []any{float64(1), float64(2)}}},
			},
			args: map[string]any{"n": json.Number("2")},
		},
		{
			name: "enum rejects a number outside the list",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"enum": []any{float64(1), float64(2)}}},
			},
			args:    map[string]any{"n": int(3)},
			wantErr: `n: value 3 is not one of [1 2]`,
		},
		{
			name: "enum accepts a string differing in case",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{"type": "string", "enum": []string{"interval", "cron"}},
				},
			},
			args: map[string]any{"kind": "Interval"},
		},
		{
			name: "enum accepts a string with surrounding spaces",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{"type": "string", "enum": []string{"interval", "cron"}},
				},
			},
			args: map[string]any{"kind": "cron "},
		},
		{
			name: "enum rejects a string outside the list",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{"type": "string", "enum": []string{"interval", "cron"}},
				},
			},
			args:    map[string]any{"kind": "weekly"},
			wantErr: `kind: value "weekly" is not one of ["interval" "cron"]`,
		},
		{
			name: "boolean enum accepts the string true",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": map[string]any{"type": "boolean", "enum": []any{true}},
				},
			},
			args: map[string]any{"enabled": "true"},
		},
		{
			name: "boolean enum accepts bool true",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": map[string]any{"type": "boolean", "enum": []any{true}},
				},
			},
			args: map[string]any{"enabled": true},
		},
		{
			name: "boolean enum rejects the string false against true",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": map[string]any{"type": "boolean", "enum": []any{true}},
				},
			},
			args:    map[string]any{"enabled": "false"},
			wantErr: `enabled: value "false" is not one of [true]`,
		},
		{
			name: "boolean enum rejects bool false against true",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": map[string]any{"type": "boolean", "enum": []any{true}},
				},
			},
			args:    map[string]any{"enabled": false},
			wantErr: `enabled: value false is not one of [true]`,
		},
		{
			name: "boolean enum rejects bool true against false",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": map[string]any{"type": "boolean", "enum": []any{false}},
				},
			},
			args:    map[string]any{"enabled": true},
			wantErr: `enabled: value true is not one of [false]`,
		},
		{
			name: "boolean enum rejects the string true against false",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": map[string]any{"type": "boolean", "enum": []any{false}},
				},
			},
			args:    map[string]any{"enabled": "true"},
			wantErr: `enabled: value "true" is not one of [false]`,
		},
		{
			name: "additionalProperties false accepts declared",
			schema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"a": map[string]any{"type": "string"}},
				"additionalProperties": false,
			},
			args: map[string]any{"a": "ok"},
		},
		{
			name: "additionalProperties false rejects unknown and reports first sorted",
			schema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"a": map[string]any{"type": "string"}},
				"additionalProperties": false,
			},
			args:    map[string]any{"z": 1, "foo": 2, "a": "ok"},
			wantErr: `unexpected argument "foo"`,
		},
		{
			name: "additionalProperties false with allOf and no top-level properties allows fields",
			schema: map[string]any{
				"type": "object",
				"allOf": []any{
					map[string]any{
						"type": "object",
						"properties": map[string]any{
							"a": map[string]any{"type": "string"},
						},
					},
				},
				"additionalProperties": false,
			},
			args: map[string]any{"a": "ok", "extra": true},
		},
		{
			name: "additionalProperties false with top-level properties still rejects even with allOf",
			schema: map[string]any{
				"type": "object",
				"allOf": []any{
					map[string]any{
						"type": "object",
						"properties": map[string]any{
							"b": map[string]any{"type": "string"},
						},
					},
				},
				"properties":           map[string]any{"a": map[string]any{"type": "string"}},
				"additionalProperties": false,
			},
			args:    map[string]any{"a": "ok", "b": "also", "extra": true},
			wantErr: `unexpected argument "b"`,
		},
		{
			name: "additionalProperties absent allows extra",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"a": map[string]any{"type": "string"}},
			},
			args: map[string]any{"a": "ok", "extra": true},
		},
		{
			name: "additionalProperties true allows extra",
			schema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"a": map[string]any{"type": "string"}},
				"additionalProperties": true,
			},
			args: map[string]any{"a": "ok", "extra": true},
		},
		{
			name: "nested property error uses dotted path",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"config": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"retries": map[string]any{"type": "integer"},
						},
					},
				},
			},
			args:    map[string]any{"config": map[string]any{"retries": "three"}},
			wantErr: `config.retries: expected an integer, got string`,
		},
		{
			name: "nested property valid",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"config": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"retries": map[string]any{"type": "integer"},
						},
					},
				},
			},
			args: map[string]any{"config": map[string]any{"retries": float64(3)}},
		},
		{
			name: "array items error names the index",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"paths": map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "string"},
					},
				},
			},
			args:    map[string]any{"paths": []any{"a", float64(2)}},
			wantErr: `paths[1]: expected a string, got number`,
		},
		{
			name: "array items valid",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"paths": map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "string"},
					},
				},
			},
			args: map[string]any{"paths": []any{"a", "b"}},
		},
		{
			name: "nested items inside an object property",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"servers": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"port": map[string]any{"type": "integer"},
							},
						},
					},
				},
			},
			args:    map[string]any{"servers": []any{map[string]any{"port": "80"}}},
			wantErr: `servers[0].port: expected an integer, got string`,
		},
		{
			name: "unknown schema keys are ignored",
			schema: map[string]any{
				"type":        "object",
				"title":       "a title",
				"description": "desc",
				"$schema":     "https://json-schema.org/draft/2020-12/schema",
				"properties": map[string]any{
					"a": map[string]any{"type": "string", "minLength": 5, "pattern": "^z"},
				},
			},
			args: map[string]any{"a": "x"},
		},
		{
			name: "non-map property subschema is ignored",
			schema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"a": "not a schema"},
			},
			args: map[string]any{"a": 5},
		},
		{
			name: "type absent still checks enum and items",
			schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tags": map[string]any{"items": map[string]any{"type": "string"}},
				},
			},
			args:    map[string]any{"tags": []any{"ok", float64(1)}},
			wantErr: `tags[1]: expected a string, got number`,
		},
		{
			name:   "unknown type word is not checked",
			schema: map[string]any{"type": "null"},
			args:   map[string]any{"x": 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateArgs(tt.schema, tt.args)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateArgs returned %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateArgs returned nil, want error %q", tt.wantErr)
			}
			if err.Error() != tt.wantErr {
				t.Errorf("error = %q, want %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestValidateArgsAgainstBuiltinSchemas(t *testing.T) {
	// The built-in schemas are the real input of the validator: a valid
	// call of read_file and grep must pass, and a broken one must name the
	// unexpected argument.
	t.Run("read_file accepts a valid call", func(t *testing.T) {
		schema := NewReadFile().Schema()
		if err := ValidateArgs(schema, map[string]any{"path": "a.txt", "offset": float64(1)}); err != nil {
			t.Fatalf("ValidateArgs: %v", err)
		}
	})

	t.Run("read_file rejects an unexpected argument", func(t *testing.T) {
		schema := NewReadFile().Schema()
		schema["additionalProperties"] = false
		err := ValidateArgs(schema, map[string]any{"path": "a.txt", "bogus": true})
		if err == nil || !strings.Contains(err.Error(), `unexpected argument "bogus"`) {
			t.Fatalf("ValidateArgs error = %v, want an unexpected argument error", err)
		}
	})

	t.Run("grep enum rejects an unknown mode", func(t *testing.T) {
		err := ValidateArgs(NewGrep().Schema(), map[string]any{"pattern": "x", "output_mode": "other"})
		if err == nil || !strings.Contains(err.Error(), `output_mode: value "other" is not one of ["files" "content"]`) {
			t.Fatalf("ValidateArgs error = %v, want the enum error", err)
		}
	})
}
