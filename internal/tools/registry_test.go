package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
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

func TestRegistryReplace(t *testing.T) {
	t.Run("swaps an instance in its slot", func(t *testing.T) {
		a1 := &registryStub{name: "alpha"}
		b := &registryStub{name: "beta"}
		c := &registryStub{name: "gamma"}
		r := NewRegistry(a1, b, c)
		a2 := &registryStub{name: "alpha"}

		removed := r.Replace([]string{"alpha"}, []Tool{a2})

		if len(removed) != 0 {
			t.Errorf("removed = %v, want none", removed)
		}
		if got := r.Names(); !slices.Equal(got, []string{"alpha", "beta", "gamma"}) {
			t.Errorf("Names = %v, want the original order", got)
		}
		if got, ok := r.Get("alpha"); !ok || got != a2 {
			t.Errorf("Get(alpha) = %v, %v; want the replacement instance", got, ok)
		}
	})

	t.Run("appends new tools in replacement order", func(t *testing.T) {
		a1 := &registryStub{name: "alpha"}
		b := &registryStub{name: "beta"}
		r := NewRegistry(a1, b)
		a2 := &registryStub{name: "alpha"}
		x := &registryStub{name: "xray"}
		y := &registryStub{name: "yankee"}

		removed := r.Replace([]string{"alpha"}, []Tool{x, a2, y})

		if len(removed) != 0 {
			t.Errorf("removed = %v, want none", removed)
		}
		if got := r.Names(); !slices.Equal(got, []string{"alpha", "beta", "xray", "yankee"}) {
			t.Errorf("Names = %v, want [alpha beta xray yankee]", got)
		}
		if got, _ := r.Get("alpha"); got != a2 {
			t.Errorf("Get(alpha) = %v, want the replacement", got)
		}
	})

	t.Run("drops removed tools and returns them in oldNames order", func(t *testing.T) {
		r := NewRegistry(
			&registryStub{name: "alpha"},
			&registryStub{name: "beta"},
			&registryStub{name: "gamma"},
		)
		x := &registryStub{name: "xray"}

		removed := r.Replace([]string{"gamma", "alpha"}, []Tool{x})

		if !slices.Equal(removed, []string{"gamma", "alpha"}) {
			t.Errorf("removed = %v, want [gamma alpha]", removed)
		}
		if got := r.Names(); !slices.Equal(got, []string{"beta", "xray"}) {
			t.Errorf("Names = %v, want [beta xray]", got)
		}
		if _, ok := r.Get("alpha"); ok {
			t.Error("alpha is still registered after being removed")
		}
		if _, ok := r.Get("gamma"); ok {
			t.Error("gamma is still registered after being removed")
		}
	})

	t.Run("skips a replacement that collides with another owner's tool", func(t *testing.T) {
		r := NewRegistry(&registryStub{name: "alpha"}, &registryStub{name: "beta"})
		originalBeta, _ := r.Get("beta")
		a2 := &registryStub{name: "alpha"}
		betaIntruder := &registryStub{name: "beta"}

		removed := r.Replace([]string{"alpha"}, []Tool{a2, betaIntruder})

		if len(removed) != 0 {
			t.Errorf("removed = %v, want none", removed)
		}
		if got, _ := r.Get("beta"); got != originalBeta {
			t.Errorf("Get(beta) = %v, want the original instance kept", got)
		}
		if got, _ := r.Get("alpha"); got != a2 {
			t.Errorf("Get(alpha) = %v, want the replacement", got)
		}
		if got := r.Names(); !slices.Equal(got, []string{"alpha", "beta"}) {
			t.Errorf("Names = %v, want [alpha beta]", got)
		}
	})

	t.Run("first duplicate in the replacement wins", func(t *testing.T) {
		r := NewRegistry(&registryStub{name: "alpha"})
		first := &registryStub{name: "alpha"}
		second := &registryStub{name: "alpha"}

		r.Replace([]string{"alpha"}, []Tool{first, second})

		if got, _ := r.Get("alpha"); got != first {
			t.Errorf("Get(alpha) = %v, want the first instance in the replacement", got)
		}
		if r.Len() != 1 {
			t.Errorf("Len = %d, want 1", r.Len())
		}
	})

	t.Run("a replacement for a missing old name appends", func(t *testing.T) {
		r := NewRegistry(&registryStub{name: "alpha"})
		fresh := &registryStub{name: "fresh"}

		removed := r.Replace([]string{"missing"}, []Tool{fresh})

		if len(removed) != 0 {
			t.Errorf("removed = %v, want none", removed)
		}
		if got := r.Names(); !slices.Equal(got, []string{"alpha", "fresh"}) {
			t.Errorf("Names = %v, want [alpha fresh]", got)
		}
	})

	t.Run("a nil and unnamed replacement is ignored", func(t *testing.T) {
		r := NewRegistry(&registryStub{name: "alpha"})
		r.Replace([]string{"alpha"}, []Tool{nil, &registryStub{name: ""}})

		if r.Len() != 0 {
			t.Errorf("Len = %d, want 0: the old tool was not claimed and no invalid tool was added", r.Len())
		}
	})
}

func TestRegistryConcurrentAccess(t *testing.T) {
	r := NewRegistry(&registryStub{name: "base"})

	var wg sync.WaitGroup
	const workers = 8
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("tool_%d", i)
			for j := 0; j < 20; j++ {
				_ = r.Register(&registryStub{name: name})
				r.Replace([]string{name}, []Tool{&registryStub{name: name}})
				_, _ = r.Get(name)
				_, _ = r.Get("base")
				_ = r.List()
				_ = r.Names()
				_ = r.Len()
			}
		}(i)
	}
	wg.Wait()

	if got, ok := r.Get("base"); !ok || got == nil {
		t.Errorf("base tool disappeared under concurrent use")
	}
	if r.Len() != workers+1 {
		t.Errorf("Len = %d, want %d", r.Len(), workers+1)
	}
}
