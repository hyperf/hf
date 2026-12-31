package checkout

import (
	"context"
	"errors"

	"github.com/hyperf/hf/openapi"
)

//hyperf:command openapi
func OpenAPI(_ context.Context, args []string) (string, error) {
	if len(args) != 1 {
		return "", errors.New("usage: shop openapi orders|portal")
	}
	text := openapi.Schema{Type: "string"}
	order := openapi.Schema{Type: "object", Required: []string{"id", "tenant", "amount", "placed_at", "version", "payload"}, Properties: map[string]openapi.Schema{
		"id": text, "tenant": text, "amount": text, "note": {Type: "string", Nullable: true}, "placed_at": text, "version": {Type: "integer"}, "payload": {},
	}}
	result := openapi.Schema{Type: "object", Required: []string{"id", "state", "steps"}, Properties: map[string]openapi.Schema{
		"id": text, "state": text, "steps": {Type: "array", Items: &text, Nullable: true},
	}}
	query := openapi.Schema{Type: "object", Required: []string{"query"}, Properties: map[string]openapi.Schema{"query": text, "operationName": text, "variables": {Type: "object", Nullable: true}}}
	reply := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": {Type: "object", Nullable: true}, "errors": {Type: "array", Items: &openapi.Schema{Type: "object"}}}}
	raw, err := openapi.Generate(args[0], "1.0",
		openapi.Operation{Service: "orders", Method: "POST", Path: "/orders", ID: "submitOrder", Body: &order, Responses: map[int]openapi.Response{
			200: {Description: "Replayed", JSON: &result}, 201: {Description: "Committed", JSON: &result}, 202: {Description: "Pending", JSON: &result}, 400: {Description: "Malformed input"}, 409: {Description: "Conflict or rollback", JSON: &result}, 413: {Description: "Request too large"}, 422: {Description: "Invalid order", JSON: &result}, 503: {Description: "Unknown commit state", JSON: &result},
		}},
		openapi.Operation{Service: "portal", Method: "POST", Path: "/graphql", ID: "queryOrder", Body: &query, Responses: map[int]openapi.Response{
			200: {Description: "GraphQL result including field errors", JSON: &reply}, 400: {Description: "Malformed input"}, 404: {Description: "Portal disabled"}, 413: {Description: "Request too large"}, 415: {Description: "JSON required"},
		}})
	return string(raw), err
}
