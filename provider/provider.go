// Package provider combines configuration data. Use Assemble or AssembleContext
// for startup and Merge for PHP configuration compatibility. Register services
// with di.Provider or generated declarations, not configuration keys.
package provider

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"
)

// LoadProviders invokes each non-nil provider in the supplied order.
// Registrations are not deduplicated. Panics propagate to the caller.
func LoadProviders(providers ...func() map[string]any) (map[string]any, error) {
	configs := make([]map[string]any, 0, len(providers))
	for _, p := range providers {
		if p != nil {
			configs = append(configs, p())
		}
	}
	return Merge(configs...)
}

// Merge recursively combines maps, appends lists and collects repeated
// scalar keys into lists. Root dependencies follow separate selection rules.
// Unsupported shapes return an error without modifying the inputs.
func Merge(configs ...map[string]any) (map[string]any, error) {
	result := make(map[string]any)
	for i, src := range configs {
		if err := mergeMap(result, src, 0); err != nil {
			return nil, fmt.Errorf("provider %d: %w", i, err)
		}
	}
	return result, nil
}

// Numeric PHP keys are reindexed by array_merge_recursive. Lists represent
// this case. Maps are restricted to keys PHP leaves as strings.
func integerKey(key string) bool {
	n, err := strconv.ParseInt(key, 10, 64)
	return err == nil && strconv.FormatInt(n, 10) == key
}

func mergeMap(dst, src map[string]any, depth int) error {
	for _, key := range slices.Sorted(maps.Keys(src)) {
		if integerKey(key) {
			return fmt.Errorf("integer key %q requires []any", key)
		}
		if depth == 0 && key == "dependencies" {
			if err := mergeDependencies(dst, src[key]); err != nil {
				return err
			}
			continue
		}
		old, found := dst[key]
		value, err := mergeValue(old, found, src[key], depth+1)
		if err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		dst[key] = value
	}
	return nil
}

func mergeDependencies(dst map[string]any, value any) error {
	deps, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("dependencies must be map[string]any, got %T", value)
	}
	out, _ := dst["dependencies"].(map[string]any)
	if out == nil {
		out = make(map[string]any)
		dst["dependencies"] = out
	}
	for _, key := range slices.Sorted(maps.Keys(deps)) {
		if integerKey(key) {
			return fmt.Errorf("dependencies: unsupported integer key %q", key)
		}
		current, hasPriority := out[key].(PriorityDefinition)
		switch incoming := deps[key].(type) {
		case string:
			if !hasPriority {
				out[key] = incoming
			}
		case PriorityDefinition:
			if len(incoming.entries) == 0 {
				return fmt.Errorf("dependencies[%q]: empty priority definition", key)
			}
			if hasPriority {
				incoming = current.Merge(incoming)
			}
			out[key] = incoming
		default:
			return fmt.Errorf("dependencies[%q]: unsupported definition %T", key, incoming)
		}
	}
	return nil
}

// Only old is owned by the merger. Every incoming map or slice is copied
// recursively before it becomes part of the result.
func mergeValue(old any, found bool, incoming any, depth int) (any, error) {
	if depth > 256 {
		return nil, fmt.Errorf("cyclic or excessively deep configuration")
	}
	switch v := incoming.(type) {
	case map[string]any:
		if obj, ok := old.(map[string]any); ok {
			return obj, mergeMap(obj, v, depth)
		}
		if !found || emptyList(old) {
			obj := make(map[string]any, len(v))
			return obj, mergeMap(obj, v, depth)
		}
		if len(v) != 0 {
			return nil, fmt.Errorf("cannot mix string keys and list items")
		}
		// PHP has a single empty array for both empty list and empty map.
		incoming = []any{}
	case []any:
		list := make([]any, len(v))
		for i, item := range v {
			child, err := mergeValue(nil, false, item, depth+1)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			list[i] = child
		}
		incoming = list
	case nil, bool, string, int, int8, int16, int32, int64, float32, float64, time.Duration:
	default:
		return nil, fmt.Errorf("unsupported value %T", incoming)
	}
	if !found {
		return incoming, nil
	}
	var items []any
	switch v := old.(type) {
	case map[string]any:
		if emptyList(incoming) {
			return v, nil
		}
		if len(v) != 0 {
			return nil, fmt.Errorf("cannot mix string keys and list items")
		}
		items = []any{}
	case []any:
		items = v
	default:
		items = []any{v}
	}
	if next, ok := incoming.([]any); ok {
		return append(items, next...), nil
	}
	return append(items, incoming), nil
}

func emptyList(value any) bool {
	list, ok := value.([]any)
	return ok && len(list) == 0
}
