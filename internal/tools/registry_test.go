package tools

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// registryStub is a tool with a configurable name. The registry only cares
// about names, order and rejection, so the stub needs no real behavior.
type registryStub struct {
	name string
}

// Name implements Tool.
func (s *registryStub) Name() string { return s.name }

// Description implements Tool.
func (s *registryStub) Description() string { return "a stub tool" }

// Schema implements Tool.
func (s *registryStub) Schema() map[string]any { return map[string]any{"type": "object"} }

// Run implements Tool.
func (s *registryStub) Run(context.Context, map[string]any) (string, error) {
	return "stub output", nil
}

func TestRegistryRegister(t *testing.T) {
	tests := []struct {
		name    string
		tool    Tool
		wantErr string
	}{
		{name: "a named tool is accepted", tool: &registryStub{name: "alpha"}},
		{name: "a nil tool is rejected", tool: nil, wantErr: "nil tool"},
		{name: "an empty name is rejected", tool: &registryStub{name: ""}, wantErr: "empty name"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRegistry()

			err := r.Register(tt.tool)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Register: %v", err)
				}
				if r.Len() != 1 {
					t.Errorf("Len = %d, want 1", r.Len())
				}
				return
			}

			if err == nil {
				t.Fatalf("Register returned no error, want one mentioning %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to mention %q", err, tt.wantErr)
			}
			if r.Len() != 0 {
				t.Errorf("Len = %d, want 0: a rejected tool must not be registered", r.Len())
			}
		})
	}
}

func TestRegistryRegisterRejectsADuplicateName(t *testing.T) {
	r := NewRegistry(&registryStub{name: "alpha"})

	err := r.Register(&registryStub{name: "alpha"})

	if err == nil {
		t.Fatal("Register returned no error for a duplicate name")
	}
	if !strings.Contains(err.Error(), "alpha") {
		t.Errorf("error = %q, want it to name the duplicated tool", err)
	}
	if r.Len() != 1 {
		t.Errorf("Len = %d, want 1: the first registration must survive", r.Len())
	}
}

func TestNewRegistryPanicsOnADuplicateName(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewRegistry did not panic on a duplicate tool name")
		}
	}()

	NewRegistry(&registryStub{name: "alpha"}, &registryStub{name: "alpha"})
}

func TestRegistryGet(t *testing.T) {
	alpha := &registryStub{name: "alpha"}
	r := NewRegistry(alpha)

	t.Run("a registered tool is found", func(t *testing.T) {
		got, ok := r.Get("alpha")
		if !ok {
			t.Fatal("Get did not find a registered tool")
		}
		if got != alpha {
			t.Errorf("Get = %v, want the registered tool", got)
		}
	})

	t.Run("an unknown tool is not found", func(t *testing.T) {
		got, ok := r.Get("missing")
		if ok {
			t.Errorf("Get found %v, want no tool", got)
		}
		if got != nil {
			t.Errorf("Get = %v, want nil", got)
		}
	})
}

func TestRegistryKeepsTheRegistrationOrder(t *testing.T) {
	r := NewRegistry(
		&registryStub{name: "gamma"},
		&registryStub{name: "alpha"},
		&registryStub{name: "beta"},
	)

	want := []string{"gamma", "alpha", "beta"}

	if got := r.Names(); !slices.Equal(got, want) {
		t.Errorf("Names = %v, want %v", got, want)
	}

	list := r.List()
	if len(list) != len(want) {
		t.Fatalf("List has %d tools, want %d", len(list), len(want))
	}
	for i, tool := range list {
		if tool.Name() != want[i] {
			t.Errorf("List[%d] = %q, want %q", i, tool.Name(), want[i])
		}
	}

	if r.Len() != len(want) {
		t.Errorf("Len = %d, want %d", r.Len(), len(want))
	}
}

func TestRegistryNamesReturnsACopy(t *testing.T) {
	r := NewRegistry(&registryStub{name: "alpha"})

	names := r.Names()
	names[0] = "hacked"

	if got := r.Names()[0]; got != "alpha" {
		t.Errorf("Names = %q, want %q: the returned slice must not alias the registry", got, "alpha")
	}
}
