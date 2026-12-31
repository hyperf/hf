package json_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	hfjson "github.com/hyperf/hf/codec/json"
)

func TestJSONInterop(t *testing.T) {
	type envelope struct {
		ID   any
		Data json.RawMessage
	}
	const doc = `{"ID":9007199254740993,"Data":{"price":1.20}}`
	in := envelope{ID: json.Number("9007199254740993"), Data: json.RawMessage(`{"price":1.20}`)}
	for _, encode := range []func(any) ([]byte, error){json.Marshal, hfjson.Encode} {
		data, err := encode(in)
		if err != nil || string(data) != doc {
			t.Fatalf("encode: %s, %v", data, err)
		}
		got, err := hfjson.Decode[envelope](append(data, '\n'))
		if err != nil || got.ID != in.ID || string(got.Data) != string(in.Data) {
			t.Fatalf("decode: %+v, %v", got, err)
		}
		var unsupported *json.UnsupportedValueError
		if _, err := encode(math.Inf(1)); !errors.As(err, &unsupported) {
			t.Fatalf("expected unsupported value, got %v", err)
		}
	}
}

func TestDecodeRejectsPartialValues(t *testing.T) {
	type item struct{ ID int }
	for _, tt := range []struct{ input, want string }{
		{`{"ID":1,"extra":true}`, `json: unknown field "extra"`},
		{`{"ID":1} null`, "json: expected one JSON value"},
		{`{"ID":1} !`, "json: expected one JSON value"},
		{"\"\xff\"", "json: invalid UTF-8"},
	} {
		got, err := hfjson.Decode[item]([]byte(tt.input))
		if got != (item{}) || err == nil || err.Error() != tt.want {
			t.Errorf("decode %q: %+v, %v", tt.input, got, err)
		}
	}
	var mismatch *json.UnmarshalTypeError
	if _, err := hfjson.Decode[item]([]byte(`{"ID":"bad"}`)); !errors.As(err, &mismatch) || mismatch.Field != "ID" {
		t.Fatalf("expected ID type error, got %v", err)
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

func TestTypedJSON(t *testing.T) {
	type item struct {
		ID    string
		Price any
		Note  *string
	}
	for _, body := range []string{`{"ID":"a","extra":0}`, `{"ID":"a"} {}`, `{"ID":"a"}!`, `{"ID":42}`, "", string([]byte{'"', 0xff, '"'})} {
		if v, err := hfjson.Decode[item]([]byte(body)); err == nil || v.ID != "" {
			t.Fatal(body, v)
		}
	}
	raw, err := hfjson.Encode(item{ID: "42", Price: json.Number("9007199254740993")})
	if err != nil {
		t.Fatal(err)
	}
	v, err := hfjson.Decode[item](raw)
	if err != nil || v.Price != json.Number("9007199254740993") || v.Note != nil {
		t.Fatal(v, err)
	}
	if _, err = hfjson.Encode(math.Inf(1)); err == nil {
		t.Fatal("infinite value")
	}
}
