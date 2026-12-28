package provider

import (
	"encoding/json"
	"testing"
)

// TestDefaultMaxTokensFor pins the default response cap chosen for a catalog
// record: a published output limit is kept when it is small and capped at
// 32768 when it is large, never raised above the published limit, and an
// unknown limit yields 0 so the wire format chooses its own fallback.
func TestDefaultMaxTokensFor(t *testing.T) {
	tests := []struct {
		name         string
		outputTokens int
		want         int
	}{
		{name: "small published limit is kept", outputTokens: 512, want: 512},
		{name: "mid published limit is kept", outputTokens: 4096, want: 4096},
		{name: "large published limit is capped", outputTokens: 524288, want: 32768},
		{name: "unknown limit yields zero", outputTokens: 0, want: 0},
		{name: "negative limit yields zero", outputTokens: -1, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DefaultMaxTokensFor(CatalogModel{OutputTokens: tt.outputTokens})
			if got != tt.want {
				t.Errorf("DefaultMaxTokensFor(output=%d) = %d, want %d",
					tt.outputTokens, got, tt.want)
			}
		})
	}
}

// TestIsTruncatedJSONError pins the truncation classification: every cut
// shape of the JSON scanner (unterminated string, after a backslash, inside
// a \u escape, a number or a partial literal) counts as truncated, while
// interior corruption, a bad final byte, wrong types, trailing garbage and a
// real trailing space the scanner reports as a synthetic-EOF-space error do
// not.
func TestIsTruncatedJSONError(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "cut after opening brace", raw: `{`, want: true},
		{name: "cut mid string", raw: `{"a":"abc`, want: true},
		{name: "cut after backslash", raw: `{"a":"abc\`, want: true},
		{name: "cut mid unicode escape", raw: `{"a":"\u00`, want: true},
		{name: "cut mid exponent", raw: `{"a":1e+`, want: true},
		{name: "cut mid exponent letter", raw: `{"a":1e`, want: true},
		{name: "cut mid true", raw: `{"a":tru`, want: true},
		{name: "cut mid false", raw: `{"a":fals`, want: true},
		{name: "cut mid null", raw: `{"a":nul`, want: true},
		{name: "cut mid number minus", raw: `{"a":-`, want: true},
		{name: "cut mid number dot", raw: `{"a":1.`, want: true},
		{name: "cut mid object key", raw: `{"a":1,"b`, want: true},
		{name: "empty input", raw: ``, want: true},
		{name: "string content ends in space", raw: `{"a":"abc `, want: true},
		{name: "cut after key colon with trailing space", raw: `{"a": `, want: true},
		{name: "cut after complete value with trailing space", raw: `{"a":1 `, want: true},
		{name: "interior bad colon", raw: `{"a";1}`, want: false},
		{name: "interior bad comma", raw: `{"a":1x"b":2}`, want: false},
		{name: "interior bad literal byte", raw: `{"a":truX,"b":2}`, want: false},
		{name: "bad final byte", raw: `{"a":1x`, want: false},
		{name: "cut then closing brace", raw: `{"a":}`, want: false},
		{name: "trailing garbage", raw: `{"a":1} trailing`, want: false},
		{name: "plain garbage", raw: `not json`, want: false},
		{name: "wrong top-level type", raw: `[1,2,3]`, want: false},
		{name: "real space after backslash", raw: `{"a":"abc\ `, want: false},
		{name: "real space in unicode escape", raw: `{"a":"\u00 `, want: false},
		{name: "real space in exponent", raw: `{"a":1e `, want: false},
		{name: "real space in true literal", raw: `{"a":tru `, want: false},
		{name: "real space after minus", raw: `{"a":- `, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var v map[string]any
			err := json.Unmarshal([]byte(tt.raw), &v)
			if err == nil {
				t.Fatalf("json.Unmarshal(%q) returned no error", tt.raw)
			}
			wrapped := &InvalidToolArgsError{Err: err}
			if got := IsTruncatedJSONError(wrapped, []byte(tt.raw)); got != tt.want {
				t.Errorf("IsTruncatedJSONError(%v, %q) = %v, want %v",
					err, tt.raw, got, tt.want)
			}
		})
	}

	if IsTruncatedJSONError(nil, nil) {
		t.Error("IsTruncatedJSONError(nil, nil) = true, want false")
	}
}
