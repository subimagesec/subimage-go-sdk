package subimage

import "encoding/json"

// Nullable is a field where null means something else than leaving the field out. Its zero
// value leaves the field out, [Null] sends null, and [Value] sends a value.
type Nullable[T any] struct {
	set   bool
	value *T
}

// Value returns a field that has a value.
func Value[T any](value T) Nullable[T] { return Nullable[T]{set: true, value: &value} }

// Null returns a field that is null.
func Null[T any]() Nullable[T] { return Nullable[T]{set: true} }

// IsZero reports whether the field is left out.
func (n Nullable[T]) IsZero() bool { return !n.set }

// MarshalJSON writes the value or null.
func (n Nullable[T]) MarshalJSON() ([]byte, error) { return json.Marshal(n.value) }

func (n Nullable[T]) sendable() any { return n.value }
