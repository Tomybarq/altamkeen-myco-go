// Package container is a small, typed service container inspired by Laravel's
// service container. Bindings are keyed by Go type; the generic helpers
// (Bind, Singleton, Instance, Make, MustMake) provide compile-time typing.
package container

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
)

// ErrNotBound is returned by Make when no factory or instance was registered
// for the requested type.
var ErrNotBound = errors.New("container: binding not found")

// Factory builds a service instance, resolving its own dependencies from the
// container passed in.
type Factory func(c *Container) (any, error)

// Container stores factories and shared instances keyed by reflect.Type.
type Container struct {
	mu        sync.RWMutex
	factories map[reflect.Type]Factory
	shared    map[reflect.Type]bool
	instances map[reflect.Type]any
	resolving map[reflect.Type]bool
}

// New returns an empty container.
func New() *Container {
	return &Container{
		factories: make(map[reflect.Type]Factory),
		shared:    make(map[reflect.Type]bool),
		instances: make(map[reflect.Type]any),
		resolving: make(map[reflect.Type]bool),
	}
}

func (c *Container) bind(t reflect.Type, f Factory, shared bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.factories[t] = f
	c.shared[t] = shared
	delete(c.instances, t)
}

func (c *Container) make(t reflect.Type) (any, error) {
	c.mu.Lock()
	if inst, ok := c.instances[t]; ok {
		c.mu.Unlock()
		return inst, nil
	}
	f, ok := c.factories[t]
	if !ok {
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrNotBound, t.String())
	}
	shared := c.shared[t]
	if shared {
		if c.resolving[t] {
			c.mu.Unlock()
			return nil, fmt.Errorf("container: circular dependency detected while resolving %s", t.String())
		}
		c.resolving[t] = true
	}
	c.mu.Unlock()

	v, err := f(c)

	c.mu.Lock()
	delete(c.resolving, t)
	if err == nil && shared {
		c.instances[t] = v
	}
	c.mu.Unlock()

	if err != nil {
		return nil, fmt.Errorf("container: build %s: %w", t.String(), err)
	}
	return v, nil
}

// typeOf returns the reflect.Type that keys T in the container.
func typeOf[T any]() reflect.Type {
	return reflect.TypeOf((*T)(nil)).Elem()
}

// Bind registers a factory that produces a fresh instance on every Make.
func Bind[T any](c *Container, f func(*Container) (T, error)) {
	c.bind(typeOf[T](), func(c *Container) (any, error) { return f(c) }, false)
}

// Singleton registers a factory whose result is cached after the first Make.
func Singleton[T any](c *Container, f func(*Container) (T, error)) {
	c.bind(typeOf[T](), func(c *Container) (any, error) { return f(c) }, true)
}

// Instance registers an already constructed value as a shared instance.
func Instance[T any](c *Container, v T) {
	t := typeOf[T]()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.instances[t] = v
	c.shared[t] = true
	delete(c.factories, t)
}

// Make resolves T.
func Make[T any](c *Container) (T, error) {
	var zero T
	v, err := c.make(typeOf[T]())
	if err != nil {
		return zero, err
	}
	out, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("container: binding for %s produced %T", typeOf[T]().String(), v)
	}
	return out, nil
}

// MustMake resolves T or panics. Use only during application bootstrapping.
func MustMake[T any](c *Container) T {
	v, err := Make[T](c)
	if err != nil {
		panic(err)
	}
	return v
}

// Has reports whether a factory or instance is registered for T.
func Has[T any](c *Container) bool {
	t := typeOf[T]()
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.instances[t]; ok {
		return true
	}
	_, ok := c.factories[t]
	return ok
}
