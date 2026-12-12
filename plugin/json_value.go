package plugin

import (
	"context"
	"encoding/json"
	"errors"
)

// JSONValue is the store key of a JSON-encoded value of type T.
type JSONValue[T any] string

var (
	// ErrDeleteJSONValue asks Update to delete the key.
	ErrDeleteJSONValue = errors.New("delete JSON value")
	// ErrKeepJSONValue asks Update to leave the key untouched.
	ErrKeepJSONValue = errors.New("keep JSON value")
)

// Decode parses a raw value, for example one returned by Store.List.
func (k JSONValue[T]) Decode(raw string) (T, error) {
	var value T
	err := json.Unmarshal([]byte(raw), &value)
	return value, err
}

// Load reads and decodes the value. A missing or empty value returns the zero
// value of T, false, and no error.
func (k JSONValue[T]) Load(store Store, user, network string) (T, bool, error) {
	raw, exists := store.Get(user, network, string(k))
	if !exists || raw == "" {
		var zero T
		return zero, false, nil
	}
	value, err := k.Decode(raw)
	return value, true, err
}

// Set encodes and replaces the value.
func (k JSONValue[T]) Set(ctx context.Context, store Store, user, network string, value T) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return store.Set(ctx, user, network, string(k), string(raw))
}

// Update atomically decodes, edits, and persists the value. A missing value
// starts with the zero value of T. An edit or decode error leaves the stored
// value untouched. The callback must not write or update the same key.
func (k JSONValue[T]) Update(ctx context.Context, store Store, user, network string, edit func(*T) error) error {
	return store.Update(ctx, user, network, string(k), func(raw string, exists bool) (string, bool, error) {
		var value T
		if exists && raw != "" {
			decoded, err := k.Decode(raw)
			if err != nil {
				return "", false, err
			}
			value = decoded
		}
		switch err := edit(&value); {
		case errors.Is(err, ErrKeepJSONValue):
			return raw, exists, nil
		case errors.Is(err, ErrDeleteJSONValue):
			return "", false, nil
		case err != nil:
			return "", false, err
		}
		encoded, err := json.Marshal(value)
		return string(encoded), true, err
	})
}
