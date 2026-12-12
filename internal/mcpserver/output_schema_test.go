package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A client is sent every tool's output schema when it connects, so each one
// stays small: the envelope, with kind narrowed to what the tool returns and
// Error for a failed read. A result of another tool's kind, or one without
// coverage, never reaches the agent as a valid result.
func TestEachToolListsASmallOutputSchemaAndKeepsToIt(t *testing.T) {
	session := connect(t, answering(func(kind string) any { return envelope(kind, nil) }, false, nil), "")
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, tool := range listed.Tools {
		encoded, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatal(err)
		}
		total += len(encoded)
		var schema struct {
			Required   []string `json:"required"`
			Properties struct {
				Kind struct {
					Enum []string `json:"enum"`
				} `json:"kind"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(encoded, &schema); err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
		want := append(append([]string{}, ReturnedKinds[tool.Name]...), ErrorKind)
		if !reflect.DeepEqual(schema.Properties.Kind.Enum, want) {
			t.Errorf("%s: its output schema allows the kinds %v, want %v", tool.Name, schema.Properties.Kind.Enum, want)
		}
		if len(schema.Required) < 9 {
			t.Errorf("%s: its output schema requires only %v of the envelope", tool.Name, schema.Required)
		}
		if len(encoded) > 4<<10 {
			t.Errorf("%s: its output schema is %d bytes, over the 4 KiB each tool may add to the tool list", tool.Name, len(encoded))
		}
	}
	if len(listed.Tools) != len(ReturnedKinds) || total == 0 {
		t.Fatalf("%d tools listed with %d bytes of output schema, want %d tools", len(listed.Tools), total, len(ReturnedKinds))
	}

	for name, document := range map[string]map[string]any{
		"a document of another tool's kind": envelope("TriageReport", nil),
		"a document without coverage":       withoutField(envelope("CollectorStatus", nil), "coverage"),
	} {
		wrong := connect(t, answering(func(string) any { return document }, false, nil), "")
		result, err := wrong.CallTool(context.Background(), &mcp.CallToolParams{Name: StatusTool, Arguments: map[string]any{}})
		if err == nil && !result.IsError {
			t.Errorf("%s was returned by %s as a valid result: %v", name, StatusTool, result.StructuredContent)
		}
	}
}

func withoutField(document map[string]any, field string) map[string]any {
	delete(document, field)
	return document
}
