package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/danushkastanley/kube-memlens/docs/runbooks"
	"github.com/danushkastanley/kube-memlens/internal/glossary"
	"github.com/danushkastanley/kube-memlens/schemas"
)

// GlossaryURI is the resource that defines every number the tools return.
const GlossaryURI = "memlens://glossary"

// SchemaURI is the resource for one published JSON Schema.
func SchemaURI(kind string, schemaVersion int) string {
	return fmt.Sprintf("memlens://schema/%s/%d", kind, schemaVersion)
}

// RunbookURI is the resource for one runbook.
func RunbookURI(name string) string { return "memlens://runbook/" + name }

// A runbook is written for a person, and some of its commands change the
// cluster or grant access. The server cannot run them, but an agent with a
// shell could, so the description says whose decision that is.
const runbookDescription = "Steps for a person to follow, written for the alert or task of the same name. " +
	"Its commands are command lines for a person, not tools of this server. Some of them change the cluster or grant access: " +
	"show those to the person and do not run them unless the person asks for that step."

// staticResource is text compiled into the binary. None of it comes from a
// cluster, so reading one needs no credentials and no tool call.
type staticResource struct {
	uri, name, title, description, mimeType string
	text                                    []byte
}

// staticResources is the fixed list: the glossary, every published schema
// and every runbook (ADR 0036, sections 2 and 5). The SDK lists resources by
// URI, so that is the order a client sees.
func staticResources() ([]staticResource, error) {
	definitions, err := json.MarshalIndent(glossary.All(), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("mcpserver: glossary: %w", err)
	}
	resources := []staticResource{{uri: GlossaryURI, name: "glossary", title: "Glossary of memory numbers", mimeType: "application/json",
		description: "What each number in a tool result means, where it is read from and what it does not prove. " +
			"A key is the field's name, or a dotted path ending in it, such as limit.bytes, where the bare name would be ambiguous. " +
			"Read it before drawing a conclusion from a number: page cache is not a leak, and working set is not RSS.",
		text: definitions}}
	for _, entry := range schemas.List() {
		content, found := schemas.Read(entry.Kind, entry.SchemaVersion)
		if !found {
			return nil, fmt.Errorf("mcpserver: schema %s is listed but cannot be read", entry.File)
		}
		description := fmt.Sprintf("JSON Schema (draft 2020-12) of a %s document with data.schemaVersion %d. Choose a schema by kind and data.schemaVersion together.",
			entry.Kind, entry.SchemaVersion)
		if entry.Kind == schemas.Envelope {
			description = "JSON Schema (draft 2020-12) of the envelope every tool result is written in: coverage, warnings, truncation and data."
		}
		resources = append(resources, staticResource{uri: SchemaURI(entry.Kind, entry.SchemaVersion),
			name:  fmt.Sprintf("schema-%s-v%d", entry.Kind, entry.SchemaVersion),
			title: fmt.Sprintf("Schema of %s, version %d", entry.Kind, entry.SchemaVersion), mimeType: "application/schema+json",
			description: description, text: content})
	}
	for _, name := range runbooks.Names() {
		// A file that is not named like a runbook, such as a README, is a
		// mistake to find when the server is built, not something to serve.
		if len(validation.IsDNS1123Label(name)) != 0 {
			return nil, fmt.Errorf("mcpserver: docs/runbooks/%s.md cannot be served: a runbook's name is lowercase letters, digits and hyphens", name)
		}
		content, found := runbooks.Read(name)
		if !found {
			return nil, fmt.Errorf("mcpserver: runbook %s is listed but cannot be read", name)
		}
		resources = append(resources, staticResource{uri: RunbookURI(name), name: "runbook-" + name, title: "Runbook: " + name, mimeType: "text/markdown",
			description: runbookDescription,
			text:        content})
	}
	return resources, nil
}

func addResources(server *mcp.Server) error {
	resources, err := staticResources()
	if err != nil {
		return err
	}
	for _, resource := range resources {
		server.AddResource(&mcp.Resource{URI: resource.uri, Name: resource.name, Title: resource.title, Description: resource.description,
			MIMEType: resource.mimeType, Size: int64(len(resource.text))},
			func(_ context.Context, request *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				if request.Params.URI != resource.uri {
					return nil, mcp.ResourceNotFoundError(request.Params.URI)
				}
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: resource.uri, MIMEType: resource.mimeType, Text: string(resource.text)}}}, nil
			})
	}
	return nil
}
