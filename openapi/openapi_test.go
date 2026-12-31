package openapi_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/hyperf/hf/openapi"
	"github.com/hyperf/hf/swagger"
)

func TestMixedOperations(t *testing.T) {
	read := swagger.Operation{
		Service: "shop", ID: "find", Method: "GET", Path: "/items/{id}",
		Responses: map[int]openapi.Response{200: {Description: "found", JSON: &openapi.Schema{Type: "string"}}},
	}
	ops := []openapi.Operation{read, {
		Service: "admin", ID: "remove", Method: "DELETE", Path: "/admin",
		Responses: map[int]swagger.Response{204: {Description: "removed"}},
	}}
	got, err := openapi.Generate("shop", "1", ops...)
	if err != nil {
		t.Fatal(err)
	}
	want, err := swagger.Generate("shop", "1", ops...)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("incompatible document: %s, %v", got, err)
	}
	var doc struct {
		OpenAPI string
		Paths   map[string]json.RawMessage
	}
	if err := json.Unmarshal(got, &doc); err != nil || doc.OpenAPI != "3.0.3" || len(doc.Paths) != 1 || doc.Paths[read.Path] == nil {
		t.Fatalf("unexpected shop document: %s, %v", got, err)
	}
	if _, err := openapi.Generate("shop", "1", read, read); err == nil {
		t.Fatal("accepted a duplicate operation")
	}
}
