// Package output is the one output contract for machine-readable documents
// (ADR 0034). New commands write through it from their first release; existing
// commands move to it at 2.0.0.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/danushkastanley/kube-memlens/internal/glossary"
)

// APIVersion is the envelope's own version. It names no served Kubernetes API.
const APIVersion = "output.kubememlens.io/v1"

// MaxDocumentBytes is the size budget for a document produced with a
// command's default limit and detail: about a third of the default limit an
// agent client puts on one tool result (ADR 0034, section 6).
const MaxDocumentBytes = 32 << 10

// Source says where the evidence came from.
type Source string

const (
	SourceDeep       Source = "deep"
	SourceRestricted Source = "restricted"
	SourceReplay     Source = "replay"
	SourceSample     Source = "sample"
)

// Completeness and freshness extend the collector's values with "unknown" for
// a command that cannot tell.
const (
	CompletenessComplete = "complete"
	CompletenessPartial  = "partial"
	FreshnessFresh       = "fresh"
	FreshnessStale       = "stale"
	Unknown              = "unknown"
)

// Target names one object a command was asked about.
type Target struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Scope is what was asked for. It never carries the kube context or cluster
// name.
type Scope struct {
	Namespace     string  `json:"namespace,omitempty"`
	AllNamespaces bool    `json:"allNamespaces,omitempty"`
	Node          string  `json:"node,omitempty"`
	Selector      string  `json:"selector,omitempty"`
	Target        *Target `json:"target,omitempty"`
}

// Coverage says what the command could see. Counts are present only when the
// command knows them.
type Coverage struct {
	Completeness   string `json:"completeness"`
	Freshness      string `json:"freshness"`
	NodesExpected  *int   `json:"nodesExpected,omitempty"`
	NodesReporting *int   `json:"nodesReporting,omitempty"`
	NodesStale     *int   `json:"nodesStale,omitempty"`
	// RemovedRecords counts the removed-container records the collector holds
	// across the cluster. It is set only for an all-namespaces read of a
	// collector that keeps them; absent means not known, not zero.
	RemovedRecords *int     `json:"removedRecords,omitempty"`
	Reasons        []string `json:"reasons,omitempty"`
}

// Warning is an operational condition. Domain caveats about the evidence stay
// in the data.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Truncation reasons.
const (
	TruncatedByLimit = "limit"
	TruncatedBySize  = "size"
)

// Truncation records one list that was cut and the call that returns more.
type Truncation struct {
	Field        string   `json:"field"`
	Reason       string   `json:"reason"`
	Returned     int      `json:"returned"`
	Available    *int     `json:"available,omitempty"`
	Limit        int      `json:"limit"`
	NextCommands []string `json:"nextCommands"`
}

// Document is the envelope every structured output is written in.
type Document struct {
	APIVersion  string       `json:"apiVersion"`
	Kind        string       `json:"kind"`
	GeneratedAt time.Time    `json:"generatedAt"`
	Source      Source       `json:"source"`
	Scope       Scope        `json:"scope"`
	Coverage    Coverage     `json:"coverage"`
	Warnings    []Warning    `json:"warnings"`
	Truncated   bool         `json:"truncated"`
	Truncation  []Truncation `json:"truncation,omitempty"`
	Data        any          `json:"data"`
	// Glossary defines the fields present in Data. It is added with full
	// detail only, and comes last so that the data is read first.
	Glossary map[string]glossary.Entry `json:"glossary,omitempty"`
}

// New starts a document whose coverage is unknown until the command says
// otherwise.
func New(kind string, generatedAt time.Time, source Source, scope Scope, data any) Document {
	return Document{
		APIVersion: APIVersion, Kind: kind, GeneratedAt: generatedAt.UTC(), Source: source, Scope: scope,
		Coverage: Coverage{Completeness: Unknown, Freshness: Unknown}, Warnings: []Warning{}, Data: data,
	}
}

// Encode renders the document as indented JSON or as YAML, each ending in one
// newline. Truncated always agrees with Truncation.
func Encode(doc Document, format string) ([]byte, error) {
	doc.Truncated = len(doc.Truncation) > 0
	if doc.Warnings == nil {
		doc.Warnings = []Warning{}
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	switch format {
	case "json":
		return append(encoded, '\n'), nil
	case "yaml":
		return yaml.JSONToYAML(encoded)
	default:
		return nil, fmt.Errorf("unsupported output format %q, want json or yaml", format)
	}
}

// Write encodes the document to w.
func Write(w io.Writer, format string, doc Document) error {
	encoded, err := Encode(doc, format)
	if err != nil {
		return err
	}
	_, err = w.Write(encoded)
	return err
}

// Fits reports whether the document's JSON stays within MaxDocumentBytes.
func Fits(doc Document) bool {
	encoded, err := Encode(doc, "json")
	return err == nil && len(encoded) <= MaxDocumentBytes
}
