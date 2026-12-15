package main

import "encoding/json"

// A local metadata snapshot derived from the user's OpenCode v2.5.1 catalog.
// It is not a list of models a given account can access.
type ModelInfo struct {
	ID        string `json:"id"`
	Context   int    `json:"context"`
	Input     int    `json:"input"`
	Output    int    `json:"output"`
	Vision    bool   `json:"vision"`
	PDF       bool   `json:"pdf"`
	Reasoning bool   `json:"reasoning"`
	Tools     bool   `json:"tools"`
}

var modelCatalog = func() map[string]ModelInfo {
	b, err := assets.ReadFile("web/provider-catalog.json")
	if err != nil {
		return nil
	}
	var c map[string]ModelInfo
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	return c
}()

func lookupModelInfo(m Model) *ModelInfo {
	v, ok := modelCatalog[m.providerKind()+"|"+m.wireProtocol()+"|"+m.Model]
	if !ok {
		return nil
	}
	return &v
}
func modelInfoList(m Model, ids []string) map[string]ModelInfo {
	out := map[string]ModelInfo{}
	for _, id := range ids {
		x := m
		x.Model = id
		if info := lookupModelInfo(x); info != nil {
			out[id] = *info
		}
	}
	return out
}
