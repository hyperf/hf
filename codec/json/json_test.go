package json_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	hfjson "github.com/hyperf/hf/codec/json"
	"github.com/hyperf/hf/serializer"
)

func TestMixedJSON(t *testing.T) {
	type envelope struct {
		ID   any
		Data json.RawMessage
	}
	const doc = `{"ID":9007199254740993,"Data":{"price":1.20}}`
	in := envelope{ID: json.Number("9007199254740993"), Data: json.RawMessage(`{"price":1.20}`)}
	for _, codec := range []struct {
		encode func(any) ([]byte, error)
		decode func([]byte) (envelope, error)
	}{
		{serializer.Encode, hfjson.Decode[envelope]},
		{hfjson.Encode, serializer.Decode[envelope]},
		{json.Marshal, hfjson.Decode[envelope]},
	} {
		data, err := codec.encode(in)
		if err != nil || string(data) != doc {
			t.Fatalf("encode: %s, %v", data, err)
		}
		got, err := codec.decode(append(data, '\n'))
		if err != nil || got.ID != in.ID || string(got.Data) != string(in.Data) {
			t.Fatalf("decode: %+v, %v", got, err)
		}
		var unsupported *json.UnsupportedValueError
		if _, err := codec.encode(math.Inf(1)); !errors.As(err, &unsupported) {
			t.Fatalf("expected unsupported value, got %v", err)
		}
	}
}

func TestDecodeRejectsPartialValues(t *testing.T) {
	type item struct{ ID int }
	for _, decode := range []func([]byte) (item, error){hfjson.Decode[item], serializer.Decode[item]} {
		for _, tt := range []struct{ input, want string }{
			{`{"ID":1,"extra":true}`, `json: unknown field "extra"`},
			{`{"ID":1} null`, "serializer: expected one JSON value"},
			{`{"ID":1} !`, "serializer: expected one JSON value"},
			{"\"\xff\"", "serializer: invalid UTF-8"},
		} {
			got, err := decode([]byte(tt.input))
			if got != (item{}) || err == nil || err.Error() != tt.want {
				t.Errorf("decode %q: %+v, %v", tt.input, got, err)
			}
		}
		var mismatch *json.UnmarshalTypeError
		if _, err := decode([]byte(`{"ID":"bad"}`)); !errors.As(err, &mismatch) || mismatch.Field != "ID" {
			t.Fatalf("expected ID type error, got %v", err)
		}
	}
}

func TestDecodeNull(t *testing.T) {
	if v, err := hfjson.Decode[*int]([]byte("null")); err != nil || v != nil {
		t.Fatalf("null pointer: %v, %v", v, err)
	}
	if v, err := hfjson.Decode[int]([]byte("null")); err != nil || v != 0 {
		t.Fatalf("null value: %v, %v", v, err)
	}
}
