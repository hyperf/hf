// Package serializer preserves the original JSON API.
// New callers can use [github.com/hyperf/hf/codec/json] directly.
package serializer

import "github.com/hyperf/hf/codec/json"

// Encode marshals value as JSON.
func Encode(value any) ([]byte, error) { return json.Encode(value) }

// Decode rejects unknown struct fields, trailing documents and malformed UTF-8.
// Dynamic numbers stay [encoding/json.Number]. Use a pointer type if null is meaningful.
// Field name matching and duplicate keys otherwise follow encoding/json.
func Decode[T any](data []byte) (T, error) { return json.Decode[T](data) }
