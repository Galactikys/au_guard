package tools_test

import (
	"context"
	"encoding/json"
	"example.org/auguard/internal/tools"
	"testing"
)

func TestStubTool(t *testing.T) {
	const want = `{"ok":true}`
	result := json.RawMessage(want)
	tool := tools.NewStubTool("fixture", result)
	result[0] = 'X'
	if tool.Name() != "fixture" {
		t.Fatal(tool.Name())
	}
	for i := 0; i < 2; i++ {
		got, err := tool.Run(context.Background(), nil)
		if err != nil || string(got) != want {
			t.Fatalf("got %q, %v", got, err)
		}
		got[0] = 'X'
	}
}
