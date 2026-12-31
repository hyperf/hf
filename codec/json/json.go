// Package json converts a single JSON document to and from typed values.
package json

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// Encode marshals value using [encoding/json.Marshal].
func Encode(value any) ([]byte, error) { return json.Marshal(value) }

// Decode reads one JSON value and returns the zero value of T on error.
// It rejects unknown struct fields, trailing data and malformed UTF-8.
// Dynamic numbers stay [encoding/json.Number]. Use a pointer type if null is meaningful.
// Field name matching and duplicate keys otherwise follow encoding/json.
func Decode[T any](data []byte) (T, error) {
	var value, zero T
	if !utf8.Valid(data) {
		return zero, errors.New("serializer: invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(&value); err != nil {
		return zero, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return zero, errors.New("serializer: expected one JSON value")
	}
	return value, nil
}
