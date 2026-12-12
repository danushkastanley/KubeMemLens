package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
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
		// What an agent reads before it trusts data.
		for _, field := range []string{"kind", "coverage", "warnings", "truncated", "data"} {
			if !slices.Contains(schema.Required, field) {
				t.Errorf("%s: its output schema does not require %s", tool.Name, field)
			}
		}
		if len(encoded) > 4<<10 {
			t.Errorf("%s: its output schema is %d bytes, over the 4 KiB each tool may add to the tool list", tool.Name, len(encoded))
		}
	}
	if len(listed.Tools) != len(ReturnedKinds) || total == 0 {
		t.Fatalf("%d tools listed with %d bytes of output schema, want %d tools", len(listed.Tools), total, len(ReturnedKinds))
	}

	// A result that does not match is a fault in the server. The agent is
	// told so in a result marked as an error, and is not sent the document.
	for name, document := range map[string]map[string]any{
		"a document of another tool's kind": envelope("TriageReport", map[string]any{"summary": "tenant-text"}),
		"a document without coverage":       withoutField(envelope("CollectorStatus", map[string]any{"summary": "tenant-text"}), "coverage"),
	} {
		wrong := connect(t, answering(func(string) any { return document }, false, nil), "")
		result, err := wrong.CallTool(context.Background(), &mcp.CallToolParams{Name: StatusTool, Arguments: map[string]any{}})
		if err != nil {
			t.Fatalf("%s became a protocol error: %v", name, err)
		}
		said, _ := json.Marshal(result.Content)
		if !result.IsError || result.StructuredContent != nil || !strings.Contains(string(said), "does not match its output schema") ||
			strings.Contains(string(said), "tenant-text") {
			t.Errorf("%s: isError=%t, structured content %v, said %s; want an error that names the fault and sends none of the document",
				name, result.IsError, result.StructuredContent, said)
		}
	}
}

// A result is sent as the server wrote it: fields in the order of the
// document, with kind near the top, and every number as it was. An MCP SDK
// given an output schema would otherwise decode and encode the document
// again, which sorts the keys and takes numbers through a float64.
func TestAResultIsSentAsItWasWritten(t *testing.T) {
	type data struct {
		SchemaVersion int    `json:"schemaVersion"`
		LimitBytes    uint64 `json:"limitBytes"`
		Message       string `json:"message"`
	}
	type document struct {
		APIVersion  string         `json:"apiVersion"`
		Kind        string         `json:"kind"`
		GeneratedAt string         `json:"generatedAt"`
		Source      string         `json:"source"`
		Scope       map[string]any `json:"scope"`
		Coverage    map[string]any `json:"coverage"`
		Warnings    []string       `json:"warnings"`
		Truncated   bool           `json:"truncated"`
		Data        data           `json:"data"`
	}
	// 2^53+1 is the first whole number a float64 cannot hold.
	written := document{"output.kubememlens.io/v1", "CollectorStatus", "2026-12-12T00:00:00Z", "deep", map[string]any{"namespace": "payments"},
		map[string]any{"completeness": "complete", "freshness": "fresh"}, []string{}, false, data{1, 1<<53 + 1, "anon > cache"}}
	want, err := json.Marshal(written)
	if err != nil {
		t.Fatal(err)
	}
	session := connect(t, answering(func(string) any { return written }, false, nil), "")
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: StatusTool, Arguments: map[string]any{}})
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("the call failed: %v, %+v", err, result)
	}
	if text, _ := result.Content[0].(*mcp.TextContent); text == nil || text.Text != string(want) {
		t.Fatalf("the text block is not the document as written:\n got %s\nwant %s", result.Content[0], want)
	}
}

func withoutField(document map[string]any, field string) map[string]any {
	delete(document, field)
	return document
}
