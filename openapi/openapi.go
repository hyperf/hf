// Package openapi generates OpenAPI 3.0.3 documents for named services.
// Its types are shared with [github.com/hyperf/hf/swagger].
package openapi

import "github.com/hyperf/hf/swagger"

// Schema describes a JSON value. The zero value accepts any JSON value.
type Schema = swagger.Schema

// Response describes an HTTP response and its optional JSON schema.
type Response = swagger.Response

// Operation describes a method and path on a named service.
type Operation = swagger.Operation

// Generate validates the operations for service and returns its JSON document.
func Generate(service, version string, ops ...Operation) ([]byte, error) {
	return swagger.Generate(service, version, ops...)
}
