// Package message defines persisted and provider-neutral transcript content.
package message

import "encoding/json"

type ModelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
}

type Part struct {
	Type  string `json:"type"`
	Text  string `json:"text,omitempty"`
	Name  string `json:"name,omitempty"`
	State any    `json:"state,omitempty"`
}

type DisplayMessage struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Text        string          `json:"text,omitempty"`
	Model       ModelRef        `json:"model"`
	Content     []Part          `json:"content,omitempty"`
	Error       string          `json:"error,omitempty"`
	Attachments []FileSnapshot  `json:"attachments,omitempty"`
	Images      []ImageSnapshot `json:"images,omitempty"`
	PDFs        []PDFSnapshot   `json:"pdfs,omitempty"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	ID           string           `json:"id"`
	Type         string           `json:"type"`
	Function     FunctionCall     `json:"function"`
	ExtraContent *GoogleToolExtra `json:"extra_content,omitempty"`
}

type GoogleToolExtra struct {
	Google struct {
		ThoughtSignature string `json:"thought_signature"`
	} `json:"google"`
}

type ChatMessage struct {
	Role          string            `json:"role"`
	WireSource    string            `json:"wire_source,omitempty"`
	Content       string            `json:"content"`
	ToolCalls     []ToolCall        `json:"tool_calls,omitempty"`
	ToolCallID    string            `json:"tool_call_id,omitempty"`
	Reasoning     string            `json:"reasoning_content,omitempty"`
	ResponseItems []json.RawMessage `json:"response_items,omitempty"`
	Images        []ImageSnapshot   `json:"images,omitempty"`
	PDFs          []PDFSnapshot     `json:"pdfs,omitempty"`
}

type ImageSnapshot struct {
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Data   string `json:"data"`
	Hash   string `json:"hash"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func (i ImageSnapshot) DataURL() string { return "data:" + i.MIME + ";base64," + i.Data }

type PDFSnapshot struct {
	Name  string `json:"name"`
	Data  string `json:"data,omitempty"`
	Hash  string `json:"hash"`
	Bytes int    `json:"bytes"`
}

func (p PDFSnapshot) DataURL() string { return "data:application/pdf;base64," + p.Data }

type FileSnapshot struct {
	Path  string `json:"path"`
	Text  string `json:"text"`
	Hash  string `json:"hash"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}
