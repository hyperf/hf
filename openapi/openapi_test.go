package openapi

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestServiceIsolation(t *testing.T) {
	op := Operation{"public", "GET", "/orders/{id}", "find", nil, map[int]Response{200: {"success", &Schema{Type: "string", Nullable: true}}, 404: {"missing", nil}}}
	secret := op
	secret.Service = "admin"
	secret.Path = "/secret"
	a, err := Generate("public", "1", op, secret)
	b, _ := Generate("public", "1", secret, op)
	if err != nil || !bytes.Equal(a, b) || strings.Contains(string(a), "secret") {
		t.Fatal(string(a), err)
	}
	var doc struct {
		OpenAPI string
		Paths   map[string]json.RawMessage
	}
	if err := json.Unmarshal(a, &doc); err != nil || doc.OpenAPI != "3.0.3" || len(doc.Paths) != 1 || doc.Paths[op.Path] == nil {
		t.Fatalf("unexpected public document: %s, %v", a, err)
	}
	for _, s := range []string{`"nullable": true`, `"404"`, `"in": "path"`} {
		if !strings.Contains(string(a), s) {
			t.Fatal(s)
		}
	}
	if _, err = Generate("unknown", "1", op); err == nil {
		t.Fatal("unknown service")
	}
	for _, f := range []func(*Operation){
		func(o *Operation) { o.ID = "find" },
		func(o *Operation) { o.Path = op.Path },
		func(o *Operation) { o.Path = "/orders/{x}" },
		func(o *Operation) { o.Path = "/{x}/{x}" },
		func(o *Operation) { o.Responses = map[int]Response{600: {"error", nil}} },
		func(o *Operation) { o.Responses = map[int]Response{304: {"unchanged", &Schema{Type: "string"}}} },
		func(o *Operation) { o.Responses = map[int]Response{101: {"upgraded", &Schema{Type: "string"}}} },
		func(o *Operation) { o.Body = &Schema{Type: "array"} },
		func(o *Operation) { o.Body = &Schema{Type: "object", Required: []string{"missing"}} },
		func(o *Operation) { o.Body = &Schema{Type: "array"}; o.Body.Items = o.Body },
	} {
		x := op
		x.Path = "/new"
		x.ID = "other"
		f(&x)
		if _, err = Generate("public", "1", op, x); err == nil {
			t.Fatal(x)
		}
	}
}
