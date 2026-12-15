// Package toolengine implements validation independent of execution and UI.
package toolengine

import (
	"encoding/json"
	"fmt"
	"math"
)

func ValidateCall(name, arguments string, tools []map[string]any) error {
	snap, e := NewSnapshot(tools)
	if e != nil {
		return e
	}
	return snap.Validate(Call{Name: name, Arguments: arguments})
}
func ValidateValue(v any, s map[string]any, path string) error {
	if s == nil {
		return nil
	}
	bad := func(msg string) error { return fmt.Errorf("%s: %s", path, msg) }
	switch s["type"] {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return bad("expected object")
		}
		props, _ := s["properties"].(map[string]any)
		req, _ := s["required"].([]any)
		for _, k := range req {
			if key, ok := k.(string); ok {
				if _, ok = m[key]; !ok {
					return bad("missing field " + key)
				}
			}
		}
		for k, x := range m {
			p, ok := props[k].(map[string]any)
			if !ok {
				if s["additionalProperties"] == false {
					return bad("unknown field " + k)
				}
				continue
			}
			if e := ValidateValue(x, p, path+"."+k); e != nil {
				return e
			}
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			return bad("expected array")
		}
		item, _ := s["items"].(map[string]any)
		for i, x := range a {
			if e := ValidateValue(x, item, fmt.Sprintf("%s[%d]", path, i)); e != nil {
				return e
			}
		}
	case "string":
		if _, ok := v.(string); !ok {
			return bad("expected string")
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return bad("expected boolean")
		}
	case "integer", "number":
		n, ok := v.(float64)
		if !ok || s["type"] == "integer" && math.Trunc(n) != n {
			return bad("expected " + fmt.Sprint(s["type"]))
		}
		if min, ok := s["minimum"].(float64); ok && n < min {
			return bad("below minimum")
		}
		if max, ok := s["maximum"].(float64); ok && n > max {
			return bad("above maximum")
		}
	}
	if values, ok := s["enum"].([]any); ok {
		want, _ := json.Marshal(v)
		match := false
		for _, x := range values {
			got, _ := json.Marshal(x)
			if string(want) == string(got) {
				match = true
				break
			}
		}
		if !match {
			return bad("not an allowed value")
		}
	}
	return nil
}
