package tools

import (
	"bytes"
	"context"
	"encoding/json"
)

type Tool interface {
	Name() string
	Run(context.Context, json.RawMessage) (json.RawMessage, error)
}
type StubTool struct {
	name   string
	result json.RawMessage
}

func NewStubTool(name string, result json.RawMessage) StubTool {
	return StubTool{name: name, result: bytes.Clone(result)}
}
func (s StubTool) Name() string { return s.name }
func (s StubTool) Run(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return bytes.Clone(s.result), nil
}

var _ Tool = StubTool{}
