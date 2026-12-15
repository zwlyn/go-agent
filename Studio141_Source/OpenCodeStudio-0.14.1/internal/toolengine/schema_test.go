package toolengine

import "testing"

func TestValidateCallContract(t *testing.T) {
	defs := []map[string]any{{"function": map[string]any{"name": "read", "parameters": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]string{"type": "string"}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20}}, "required": []string{"path"}, "additionalProperties": false}}}}
	for _, tc := range []struct {
		name, args string
		ok         bool
	}{{"read", `{"path":"a","limit":20}`, true}, {"read", `{"path":12}`, false}, {"read", `{"limit":1}`, false}, {"read", `{"path":"a","unknown":true}`, false}, {"read", `{"path":"a","limit":1.5}`, false}, {"read", `{"path":"a","limit":21}`, false}, {"write", `{}`, false}} {
		if e := ValidateCall(tc.name, tc.args, defs); (e == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, e)
		}
	}
}
