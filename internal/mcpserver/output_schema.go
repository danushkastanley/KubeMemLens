package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/danushkastanley/kube-memlens/schemas"
)

// ErrorKind is the kind of the document a failed read returns, from any tool.
const ErrorKind = "Error"

// ReturnedKinds is the kinds of document each tool returns when it succeeds.
// A failed read returns an Error document instead.
var ReturnedKinds = map[string][]string{
	TriageTool:    {"TriageReport"},
	ExplainTool:   {"Explanation"},
	HistoryTool:   {"PodMemoryHistory", "MemoryTrendReport"},
	RecommendTool: {"Recommendation"},
	CompareTool:   {"ReplicaComparison"},
	StatusTool:    {"CollectorStatus"},
}

// outputSchema is the schema a tool lists for its result: the envelope every
// document is written in, with kind narrowed to what the tool returns. The
// schema of each kind's data is not inlined. A client is sent every tool's
// output schema when it connects, and the data schemas of the six tools come
// to about 500 KiB against about 30 KiB for six envelopes; they are served as
// resources instead (ADR 0036, What is built).
func outputSchema(tool string) (*jsonschema.Schema, error) {
	kinds := ReturnedKinds[tool]
	if len(kinds) == 0 {
		return nil, fmt.Errorf("mcpserver: %s has no kind of document to return", tool)
	}
	content, found := schemas.Read(schemas.Envelope, schemas.EnvelopeVersion)
	if !found {
		return nil, fmt.Errorf("mcpserver: the envelope schema is not published")
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(content, &schema); err != nil {
		return nil, fmt.Errorf("mcpserver: envelope schema: %w", err)
	}
	kind := schema.Properties["kind"]
	if kind == nil {
		return nil, fmt.Errorf("mcpserver: the envelope schema has no kind")
	}
	var where []string
	for _, name := range append(append([]string{}, kinds...), ErrorKind) {
		versions := schemas.Versions(name)
		if len(versions) == 0 {
			return nil, fmt.Errorf("mcpserver: %s returns %s, which has no published schema", tool, name)
		}
		kind.Enum = append(kind.Enum, name)
		for _, version := range versions {
			where = append(where, SchemaURI(name, version))
		}
	}
	// The envelope's own identifier would be repeated by six tools.
	schema.ID = ""
	schema.Title = "A result of " + tool
	schema.Description = "The envelope of a KubeMemLens output document. Read coverage, warnings and truncated before data. " +
		"kind is " + ErrorKind + " when the read failed. The schema of data, by kind and data.schemaVersion, is one of these resources: " +
		strings.Join(where, ", ") + "."
	return &schema, nil
}
