// Package mcpserver is the Model Context Protocol surface of KubeMemLens: the
// tool definitions an agent sees and their mapping to the builders the CLI
// uses (ADR 0036). It is the only package that imports the MCP SDK.
//
// Everything an agent is shown about a tool (name, title, description,
// schema, annotations) is a constant compiled into the binary and never
// carries cluster data (agent output threat model, rule R5).
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerName is the implementation name sent to clients.
const ServerName = "kube-memlens"

// Config is what the server is built from. Each tool is backed by a function
// the CLI supplies, so the server adds no logic of its own. A function
// answers one call with an ADR 0034 document; when failed is true the
// document is of kind Error.
type Config struct {
	// Version is the KubeMemLens version sent to clients.
	Version   string
	Triage    func(ctx context.Context, input TriageInput) (document any, failed bool)
	Explain   func(ctx context.Context, input ExplainInput) (document any, failed bool)
	History   func(ctx context.Context, input HistoryInput) (document any, failed bool)
	Recommend func(ctx context.Context, input RecommendInput) (document any, failed bool)
	Compare   func(ctx context.Context, input CompareInput) (document any, failed bool)
	Status    func(ctx context.Context, input StatusInput) (document any, failed bool)
}

// New builds the server with its fixed lists of tools, resources and prompts.
func New(config Config) (*mcp.Server, error) {
	if config.Triage == nil || config.Explain == nil || config.History == nil || config.Recommend == nil || config.Compare == nil ||
		config.Status == nil {
		return nil, fmt.Errorf("mcpserver: every tool needs its function")
	}
	// Empty capabilities switch off logging, which the protocol has
	// deprecated, and say that the lists of tools, resources and prompts
	// never change and that no resource can be subscribed to.
	server := mcp.NewServer(&mcp.Implementation{Name: ServerName, Title: "KubeMemLens", Version: config.Version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{},
			Resources: &mcp.ResourceCapabilities{}, Prompts: &mcp.PromptCapabilities{}}})
	for _, add := range []func(*mcp.Server) error{
		func(s *mcp.Server) error {
			return addTool(s, TriageTool, "Rank memory findings", triageDescription, narrowTriageInput, config.Triage)
		},
		func(s *mcp.Server) error {
			return addTool(s, ExplainTool, "Explain memory use", explainDescription, narrowExplainInput, config.Explain)
		},
		func(s *mcp.Server) error {
			return addTool(s, HistoryTool, "Show memory over time", historyDescription, narrowHistoryInput, config.History)
		},
		func(s *mcp.Server) error {
			return addTool(s, RecommendTool, "Suggest next steps", recommendDescription, narrowRecommendInput, config.Recommend)
		},
		func(s *mcp.Server) error {
			return addTool(s, CompareTool, "Compare with replicas", compareDescription, narrowCompareInput, config.Compare)
		},
		func(s *mcp.Server) error {
			return addTool(s, StatusTool, "Check what can be seen", statusDescription, nil, config.Status)
		},
	} {
		if err := add(server); err != nil {
			return nil, err
		}
	}
	if err := addResources(server); err != nil {
		return nil, err
	}
	addPrompts(server)
	return server, nil
}

// addTool registers one read-only tool. Its input schema is inferred from the
// input type and then narrowed to the values the CLI accepts, so that an
// agent cannot send others.
func addTool[Input any](server *mcp.Server, name, title, description string, narrow func(*jsonschema.Schema),
	answer func(context.Context, Input) (any, bool)) error {
	schema, err := jsonschema.For[Input](nil)
	if err != nil {
		return fmt.Errorf("mcpserver: input schema of %s: %w", name, err)
	}
	if narrow != nil {
		narrow(schema)
	}
	result, err := outputSchema(name)
	if err != nil {
		return err
	}
	resolved, err := result.Resolve(nil)
	if err != nil {
		return fmt.Errorf("mcpserver: output schema of %s: %w", name, err)
	}
	notDestructive, closedWorld := false, false
	mcp.AddTool(server, &mcp.Tool{
		Name: name, Title: title, Description: description, InputSchema: schema, OutputSchema: result,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: &notDestructive, OpenWorldHint: &closedWorld},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input Input) (*mcp.CallToolResult, any, error) {
		document, failed := answer(ctx, input)
		if document == nil {
			return &mcp.CallToolResult{IsError: failed}, nil, nil
		}
		// A failed read is a tool result, not a protocol error, so the agent
		// sees the Error document's code and remedy.
		return documentResult(name, resolved, document, failed)
	})
	return nil
}

// ServeStdio serves one client on standard input and output until the client
// closes its end or ctx is done. Only MCP messages are written to standard
// output.
func ServeStdio(ctx context.Context, config Config) error {
	server, err := New(config)
	if err != nil {
		return err
	}
	return server.Run(ctx, &mcp.StdioTransport{})
}

// documentResult writes the document once, as structuredContent and as the
// text block, after checking it against the tool's output schema. The SDK is
// handed no output of its own: given one and an output schema it decodes the
// document into a map and encodes it again, which sorts the keys, so kind is
// no longer near the top, and takes every number through a float64.
func documentResult(tool string, schema *jsonschema.Resolved, document any, failed bool) (*mcp.CallToolResult, any, error) {
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, nil, fmt.Errorf("%s could not write its result; this is a fault in KubeMemLens", tool)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil || schema.Validate(decoded) != nil {
		// The validator's message can quote the document, so it is not
		// passed on. The SDK turns this into a result marked as an error.
		return nil, nil, fmt.Errorf("%s built a result that does not match its output schema, so it was not sent; this is a fault in KubeMemLens, not in the request", tool)
	}
	return &mcp.CallToolResult{IsError: failed, StructuredContent: json.RawMessage(encoded),
		Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}}, nil, nil
}
