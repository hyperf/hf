// Package openapi generates OpenAPI 3.0.3 documents for named services.
package openapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Schema covers the subset used by JSON route contracts. Use a zero
// schema for an unconstrained JSON value, e.g. an arbitrary payload.
type Schema struct {
	Type       string            `json:"type,omitempty"`
	Format     string            `json:"format,omitempty"`
	Nullable   bool              `json:"nullable,omitempty"`
	Properties map[string]Schema `json:"properties,omitempty"`
	Required   []string          `json:"required,omitempty"`
	Items      *Schema           `json:"items,omitempty"`
}

func (s Schema) validate(depth int) error {
	if depth > 32 {
		return errors.New("schema exceeds 32 levels")
	}
	switch s.Type {
	case "string", "integer", "number", "boolean", "array", "object":
	case "":
		if s.Nullable || s.Format != "" {
			return errors.New("missing schema type")
		}
	default:
		return fmt.Errorf("invalid schema type %q", s.Type)
	}
	if (s.Items != nil) != (s.Type == "array") {
		return errors.New("array items mismatch")
	}
	if s.Items != nil {
		if err := s.Items.validate(depth + 1); err != nil {
			return err
		}
	}
	if s.Type != "object" && len(s.Properties)+len(s.Required) > 0 {
		return errors.New("object properties mismatch")
	}
	seen := map[string]bool{}
	for _, name := range s.Required {
		if _, ok := s.Properties[name]; !ok || seen[name] {
			return fmt.Errorf("invalid required property %q", name)
		}
		seen[name] = true
	}
	for _, v := range s.Properties {
		if err := v.validate(depth + 1); err != nil {
			return err
		}
	}
	return nil
}

// Response describes an HTTP response and its optional JSON schema.
type Response struct {
	Description string
	// A nil schema describes a response without a specified body format.
	JSON *Schema
}

// Operation describes a method and path on a named service.
type Operation struct {
	Service, Method, Path, ID string
	Body                      *Schema
	Responses                 map[int]Response
}

type obj = map[string]any

func content(s *Schema) obj { return obj{"application/json": obj{"schema": s}} }

var slot = regexp.MustCompile(`^\{([a-zA-Z_][a-zA-Z0-9_-]*)\}$`)

// Generate validates the operations for service and returns its JSON document.
func Generate(service, version string, ops ...Operation) ([]byte, error) {
	if strings.TrimSpace(service) == "" || strings.TrimSpace(version) == "" {
		return nil, errors.New("missing service or version")
	}
	paths := map[string]obj{}
	ids := map[string]bool{}
	shapes := map[string]string{}
	for _, op := range ops {
		if op.Service != service {
			continue
		}
		method := strings.ToLower(op.Method)
		switch method {
		case "get", "put", "post", "delete", "options", "head", "patch", "trace":
		default:
			return nil, fmt.Errorf("unsupported method %q", method)
		}
		if op.ID == "" || ids[op.ID] || len(op.Responses) == 0 || !strings.HasPrefix(op.Path, "/") || strings.ContainsAny(op.Path, " ?#\n\r\t") {
			return nil, fmt.Errorf("invalid operation %q", op.ID)
		}
		ids[op.ID] = true
		params := []obj{}
		names := map[string]bool{}
		parts := strings.Split(op.Path, "/")
		for i, s := range parts {
			if !strings.ContainsAny(s, "{}") {
				continue
			}
			m := slot.FindStringSubmatch(s)
			if m == nil || names[s] {
				return nil, fmt.Errorf("invalid path parameter %q", s)
			}
			names[s] = true
			parts[i] = "{}"
			params = append(params, obj{"name": m[1], "in": "path", "required": true, "schema": Schema{Type: "string"}})
		}
		shape := strings.Join(parts, "/")
		if prev := shapes[shape]; prev != "" && prev != op.Path {
			return nil, fmt.Errorf("ambiguous path %q", op.Path)
		}
		shapes[shape] = op.Path
		if paths[op.Path] == nil {
			paths[op.Path] = obj{}
		}
		if paths[op.Path][method] != nil {
			return nil, fmt.Errorf("duplicate route %s %s", method, op.Path)
		}
		responses := map[int]obj{}
		for code, r := range op.Responses {
			if code < 100 || code > 599 || r.Description == "" {
				return nil, fmt.Errorf("invalid status %d", code)
			}
			res := obj{"description": r.Description}
			if r.JSON != nil {
				if err := r.JSON.validate(0); err != nil {
					return nil, err
				}
				if code < 200 || code == http.StatusNotModified || code == http.StatusNoContent || method == "head" {
					return nil, errors.New("unexpected response body")
				}
				res["content"] = content(r.JSON)
			}
			responses[code] = res
		}
		item := obj{"operationId": op.ID, "responses": responses}
		if len(params) > 0 {
			item["parameters"] = params
		}
		if op.Body != nil {
			if err := op.Body.validate(0); err != nil {
				return nil, err
			}
			item["requestBody"] = obj{"required": true, "content": content(op.Body)}
		}
		paths[op.Path][method] = item
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no operations for service %q", service)
	}
	return json.MarshalIndent(obj{"openapi": "3.0.3", "info": obj{"title": service, "version": version}, "paths": paths}, "", "  ")
}
