package plugin

import (
	"fmt"
	"sort"
	"sync"
)

// Registry stores named plugin factories.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]func() Plugin
}

// NewRegistry returns an empty plugin registry.
func NewRegistry() *Registry {
	return &Registry{
		factories: make(map[string]func() Plugin),
	}
}

// DefaultRegistry is the global registry populated by package-level Register
// calls from plugin init functions.
var DefaultRegistry = NewRegistry()

// Register adds a plugin factory to the registry. It invokes factory once to
// determine the plugin's name and panics if factory is nil, returns nil,
// returns an empty name, or if a plugin with the same name is already
// registered.
func (r *Registry) Register(factory func() Plugin) {
	if factory == nil {
		panic("plugin: Register factory is nil")
	}
	p := factory()
	if p == nil {
		panic("plugin: Register factory returned nil plugin")
	}
	name := p.Name()
	if name == "" {
		panic("plugin: Register plugin returned empty name")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.factories == nil {
		r.factories = make(map[string]func() Plugin)
	}
	if _, exists := r.factories[name]; exists {
		panic(fmt.Sprintf("plugin: duplicate registration for %q", name))
	}
	r.factories[name] = factory
}

// Lookup returns the factory registered under name, if any.
func (r *Registry) Lookup(name string) (func() Plugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.factories[name]
	return f, ok
}

// Registered returns the sorted names of all plugins in the registry.
func (r *Registry) Registered() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.factories))
	for name := range r.factories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Register adds a plugin factory to DefaultRegistry. Plugins typically call
// this from an init function.
func Register(factory func() Plugin) {
	DefaultRegistry.Register(factory)
}

// Registered returns the sorted names of all plugins registered in
// DefaultRegistry.
func Registered() []string {
	return DefaultRegistry.Registered()
}
