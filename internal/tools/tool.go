// Package tools defines everything the model can call.
//
// The Tool interface is compatibility surface: tool names, their descriptions
// and their JSON schemas are what the model sees, so changing them changes
// the behavior of every model that uses them.
//
// The registry is built explicitly and injected. There is no package-level
// registry — the composition root in internal/app wires the tools it wants.
package tools

import (
	"context"
	"fmt"
)

// Tool is anything the model can call.
type Tool interface {
	// Name is the identifier the model uses to call the tool. It is
	// unique across the registry.
	Name() string

	// Description tells the model what the tool does and when to use
	// it. It is part of the prompt, so it states the constraints that
	// matter: required arguments, platform behavior, side effects.
	Description() string

	// Schema is the JSON Schema of the arguments, as a map.
	Schema() map[string]any

	// Run executes the tool and returns the text the model will see.
	// An error is reported to the model as a precise fact; a failed
	// tool never returns a fabricated success.
	Run(ctx context.Context, args map[string]any) (string, error)
}

// Gated is an optional interface for a tool that only applies sometimes.
//
// A gated tool is registered like every other one and is offered to the
// model only while Enabled reports true. The factory tools are the reason:
// a playbook tool is useful while a factory is active and noise otherwise,
// and a tool the model is offered is a tool it calls.
type Gated interface {
	Enabled() bool
}

// Offered reports whether a tool is offered to the model.
func Offered(t Tool) bool {
	if t == nil {
		return false
	}
	if gated, ok := t.(Gated); ok {
		return gated.Enabled()
	}
	return true
}

// DisplayNamer is an optional interface for a tool whose wire-safe name is
// not the name a person should read. An MCP tool uses it to keep the
// original "server/tool" spelling for diagnostics.
type DisplayNamer interface {
	DisplayName() string
}

// PermissionNamer is an optional interface for a tool whose permission
// rules use a different name from the wire-safe name the model calls.
// An MCP tool returns its original "server/tool" spelling here.
type PermissionNamer interface {
	PermissionName() string
}

// PermissionName returns the name a permission rule uses for a tool.
func PermissionName(t Tool) string {
	if t == nil {
		return ""
	}
	if named, ok := t.(PermissionNamer); ok {
		if name := named.PermissionName(); name != "" {
			return name
		}
	}
	return t.Name()
}

// DisplayName returns the human-readable name of a tool.
func DisplayName(t Tool) string {
	if t == nil {
		return ""
	}
	if named, ok := t.(DisplayNamer); ok {
		if name := named.DisplayName(); name != "" {
			return name
		}
	}
	return t.Name()
}

// Registry resolves tools by name.
//
// The zero value is not usable; build one with NewRegistry or Register.
type Registry struct {
	tools map[string]Tool
	order []string
}

// NewRegistry returns a registry holding the given tools, in order.
func NewRegistry(list ...Tool) *Registry {
	r := &Registry{tools: make(map[string]Tool, len(list))}
	for _, t := range list {
		// A duplicate name is a wiring bug in the composition root, and
		// silently keeping the first one would hide it.
		if err := r.Register(t); err != nil {
			panic(err)
		}
	}
	return r
}

// Register adds a tool to the registry.
func (r *Registry) Register(t Tool) error {
	if t == nil {
		return fmt.Errorf("register tool: nil tool")
	}
	name := t.Name()
	if name == "" {
		return fmt.Errorf("register tool: empty name")
	}
	if r.tools == nil {
		r.tools = make(map[string]Tool)
	}
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("register tool: %q is already registered", name)
	}
	r.tools[name] = t
	r.order = append(r.order, name)
	return nil
}

// Get returns the tool with the given name.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// List returns the tools in registration order.
func (r *Registry) List() []Tool {
	out := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

// Names returns the tool names in registration order.
func (r *Registry) Names() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// Len returns the number of registered tools.
func (r *Registry) Len() int {
	return len(r.order)
}
