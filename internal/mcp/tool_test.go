package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/eddyszucs/benett-harness/internal/tools"
)

func TestToolAnnotationsAreDecoded(t *testing.T) {
	tests := []struct {
		name string
		data string
		want ToolAnnotations
	}{
		{
			name: "readOnlyHint true",
			data: `{"name":"read","annotations":{"readOnlyHint":true}}`,
			want: ToolAnnotations{ReadOnlyHint: true},
		},
		{
			name: "readOnlyHint false",
			data: `{"name":"write","annotations":{"readOnlyHint":false}}`,
			want: ToolAnnotations{ReadOnlyHint: false},
		},
		{
			name: "no annotations at all",
			data: `{"name":"plain"}`,
			want: ToolAnnotations{ReadOnlyHint: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tool Tool
			if err := json.Unmarshal([]byte(tt.data), &tool); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if tool.Annotations != tt.want {
				t.Errorf("the annotations = %+v, want %+v", tool.Annotations, tt.want)
			}
		})
	}
}

func TestToolsListCarriesTheAnnotations(t *testing.T) {
	transport := &fakeTransport{answers: map[string][]*message{
		methodDiscover: {result(discoverResult{
			ResultType:        "complete",
			SupportedVersions: []string{VersionModern},
		})},
		methodToolsList: {&message{Result: json.RawMessage(`{"tools":[
			{"name":"read","annotations":{"readOnlyHint":true}},
			{"name":"write"}
		]}`)}},
	}}

	client, err := NewClient(context.Background(), transport)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	defs, err := client.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(defs) != 2 {
		t.Fatalf("the tools = %d, want two", len(defs))
	}
	if !defs[0].Annotations.ReadOnlyHint {
		t.Errorf("the annotations of %q = %+v, want readOnlyHint", defs[0].Name, defs[0].Annotations)
	}
	if defs[1].Annotations.ReadOnlyHint {
		t.Errorf("the annotations of %q = %+v, want no readOnlyHint", defs[1].Name, defs[1].Annotations)
	}
}

func TestToolDeferredAndConcurrencySafe(t *testing.T) {
	tests := []struct {
		name      string
		deferred  bool
		readOnly  bool
		wantDefer bool
		wantSafe  bool
	}{
		{
			name:      "a deferred read-only tool",
			deferred:  true,
			readOnly:  true,
			wantDefer: true,
			wantSafe:  true,
		},
		{
			name:      "an eager write tool",
			deferred:  false,
			readOnly:  false,
			wantDefer: false,
			wantSafe:  false,
		},
		{
			name:      "an eager read-only tool",
			deferred:  false,
			readOnly:  true,
			wantDefer: false,
			wantSafe:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tl := &tool{
				server:   "helper",
				def:      Tool{Name: "echo", Annotations: ToolAnnotations{ReadOnlyHint: tt.readOnly}},
				deferred: tt.deferred,
			}

			if got := tl.Deferred(); got != tt.wantDefer {
				t.Errorf("Deferred() = %v, want %v", got, tt.wantDefer)
			}
			if got := tl.ConcurrencySafe(map[string]any{"text": "hi"}); got != tt.wantSafe {
				t.Errorf("ConcurrencySafe() = %v, want %v", got, tt.wantSafe)
			}
			if got := tools.IsDeferred(tl); got != tt.wantDefer {
				t.Errorf("tools.IsDeferred() = %v, want %v", got, tt.wantDefer)
			}
			if got := tools.IsConcurrencySafe(tl, nil); got != tt.wantSafe {
				t.Errorf("tools.IsConcurrencySafe() = %v, want %v", got, tt.wantSafe)
			}
		})
	}
}

func TestToolUsesTheSharedThirdPartyNotice(t *testing.T) {
	if mcpThirdPartyNotice != tools.ThirdPartyNotice {
		t.Errorf("the notice = %q, want the notice of the tools package", mcpThirdPartyNotice)
	}
}
