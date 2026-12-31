// Package contract keeps the HTTP route and its explicit OpenAPI operation together.
package contract

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/hyperf/hf/openapi"
	"github.com/hyperf/hf/validation"
	"github.com/hyperf/hf/web"
)

type Preview struct {
	Title string `json:"title"`
}

//hyperf:route POST /products/{sku}/preview
func Show(r *http.Request) (web.Response, error) {
	in, err := web.BindJSON(r, 16384, validation.FormRequest[Preview]{Authorize: validation.Allow})
	if err != nil {
		return web.Response{}, err
	}
	sku, err := url.PathUnescape(r.PathValue("sku"))
	if err != nil || strings.TrimSpace(in.Title) == "" {
		return web.Response{}, &web.HTTPError{Status: 422, Message: "expected SKU and title"}
	}
	return web.JSON(200, map[string]string{"sku": sku, "title": in.Title})
}

func Operation() openapi.Operation {
	str := openapi.Schema{Type: "string"}
	return openapi.Operation{Service: "catalog", Method: "POST", Path: "/products/{sku}/preview", ID: "previewProduct",
		Body: &openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"title": str}, Required: []string{"title"}},
		Responses: map[int]openapi.Response{
			200: {Description: "Product preview", JSON: &openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"sku": str, "title": str}, Required: []string{"sku", "title"}}},
			400: {Description: "Invalid JSON"},
			413: {Description: "Request too large"},
			415: {Description: "Expected application/json"},
			422: {Description: "Missing or blank title"},
		},
	}
}

//hyperf:command catalog schema
//hf:summary Print the catalog preview contract as OpenAPI JSON.
func Schema(ctx context.Context, args []string) (string, error) {
	if len(args) != 0 {
		return "", errors.New("usage: catalog schema")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := openapi.Generate("catalog", "1.0.0", Operation())
	return string(data), err
}
