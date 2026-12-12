package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/danushkastanley/kube-memlens/internal/memoryhistory"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
	"github.com/danushkastanley/kube-memlens/schemas"
)

// publishedDocument is one output kind, the data schema versions it is
// written with, and the Go type its data is encoded from.
type publishedDocument struct {
	kind     string
	versions []int
	data     func() (*jsonschema.Schema, error)
}

func dataOf[T any]() func() (*jsonschema.Schema, error) {
	return func() (*jsonschema.Schema, error) { return jsonschema.For[T](nil) }
}

// publishedDocuments is every kind written in the ADR 0034 envelope today.
// A kind or version added to a command belongs here, and its schema file in
// schemas/ is regenerated with `make schemas`.
var publishedDocuments = []publishedDocument{
	{output.KindError, []int{1}, dataOf[output.ErrorData]()},
	{triage.Kind, []int{triage.SchemaVersion, triage.RestrictedSchemaVersion}, dataOf[triage.Report]()},
	{kindExplanation, []int{3, podCgroupExplanationSchemaVersion, notRunningExplanationSchemaVersion}, dataOf[explanationDocument]()},
	{kindExplanation, []int{4}, dataOf[restrictedReport]()},
	{kindRecommendation, []int{1}, dataOf[recommendationDocument]()},
	{kindRecommendation, []int{2}, dataOf[restrictedReport]()},
	{kindCollectorStatus, []int{1}, dataOf[collectorStatusData]()},
	{kindPodMemoryHistory, []int{1}, dataOf[podMemoryHistory]()},
	{kindMemoryTrendReport, []int{1}, dataOf[memoryhistory.Report]()},
	{kindReplicaComparison, []int{1}, dataOf[replicaComparison]()},
}

// openObjects removes the closed-object rule the generator puts on every
// struct: consumers ignore fields they do not know, so an additive change
// stays in the same version (ADR 0034, section 2).
func openObjects(schema *jsonschema.Schema) {
	if schema == nil {
		return
	}
	if extra := schema.AdditionalProperties; extra != nil && extra.Not != nil && len(schema.Properties) > 0 {
		schema.AdditionalProperties = nil
	}
	openObjects(schema.AdditionalProperties)
	openObjects(schema.Items)
	for _, property := range schema.Properties {
		openObjects(property)
	}
	for _, list := range [][]*jsonschema.Schema{schema.AnyOf, schema.OneOf, schema.AllOf, schema.PrefixItems} {
		for _, item := range list {
			openObjects(item)
		}
	}
}

// envelopeDocument stands for the envelope alone: any kind, and data that
// says which version it is.
var envelopeDocument = publishedDocument{kind: schemas.Envelope, versions: []int{schemas.EnvelopeVersion}}

// documentSchema is the envelope with its kind fixed and its data described
// for one data schema version, or for envelopeDocument the envelope alone.
func documentSchema(document publishedDocument, version int) ([]byte, error) {
	envelope, err := jsonschema.For[output.Document](nil)
	if err != nil {
		return nil, err
	}
	envelope.Schema = "https://json-schema.org/draft/2020-12/schema"
	envelope.Description = "A KubeMemLens output document (apiVersion " + output.APIVersion + "). " +
		"Consumers select a decoder by kind and data.schemaVersion together, and ignore fields they do not know."
	envelope.Properties["apiVersion"] = &jsonschema.Schema{Const: jsonschema.Ptr[any](output.APIVersion)}
	var data *jsonschema.Schema
	if document.data == nil {
		envelope.ID = "urn:kubememlens:output:v1"
		envelope.Title = "The envelope of every output document"
		data = &jsonschema.Schema{Type: "object", Required: []string{"schemaVersion"},
			Properties: map[string]*jsonschema.Schema{"schemaVersion": {Type: "integer"}}}
	} else {
		if data, err = document.data(); err != nil {
			return nil, err
		}
		if data.Properties["schemaVersion"] == nil {
			return nil, fmt.Errorf("the data of %s has no schemaVersion", document.kind)
		}
		data.Properties["schemaVersion"] = &jsonschema.Schema{Const: jsonschema.Ptr[any](version)}
		envelope.ID = fmt.Sprintf("urn:kubememlens:output:v1:%s:%d", document.kind, version)
		envelope.Title = fmt.Sprintf("%s, data schema version %d", document.kind, version)
		envelope.Properties["kind"] = &jsonschema.Schema{Const: jsonschema.Ptr[any](document.kind)}
	}
	envelope.Properties["source"] = &jsonschema.Schema{Type: "string", Enum: []any{
		string(output.SourceDeep), string(output.SourceRestricted), string(output.SourceReplay), string(output.SourceSample)}}
	envelope.Properties["generatedAt"] = &jsonschema.Schema{Type: "string", Format: "date-time"}
	envelope.Properties["data"] = data
	openObjects(envelope)
	// The library writes these four after the properties; a reader wants
	// them first.
	header := struct {
		Schema      string `json:"$schema"`
		ID          string `json:"$id"`
		Title       string `json:"title"`
		Description string `json:"description"`
	}{envelope.Schema, envelope.ID, envelope.Title, envelope.Description}
	envelope.Schema, envelope.ID, envelope.Title, envelope.Description = "", "", "", ""
	top, err := json.MarshalIndent(header, "", "  ")
	if err != nil {
		return nil, err
	}
	body, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return nil, err
	}
	encoded := append(bytes.TrimSuffix(top, []byte("\n}")), ',')
	encoded = append(encoded, bytes.TrimPrefix(body, []byte("{"))...)
	return append(encoded, '\n'), nil
}

// The files in schemas/ are the contract consumers code against, so a change
// to a document type must show up as a schema change in review. Regenerate
// with `make schemas`.
func TestPublishedSchemasMatchTheDocumentTypes(t *testing.T) {
	directory := filepath.Join("..", "..", "schemas")
	update := os.Getenv("UPDATE_SCHEMAS") == "1"
	var expected []string
	for _, document := range append([]publishedDocument{envelopeDocument}, publishedDocuments...) {
		for _, version := range document.versions {
			name := schemas.FileName(document.kind, version)
			expected = append(expected, name)
			generated, err := documentSchema(document, version)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if update {
				if err := os.WriteFile(filepath.Join(directory, name), generated, 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			published, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				t.Errorf("schemas/%s is not published: run `make schemas`", name)
			} else if !bytes.Equal(published, generated) {
				t.Errorf("schemas/%s no longer matches the type its document is encoded from: run `make schemas` and review the change", name)
			}
		}
	}
	listing, err := filepath.Glob(filepath.Join(directory, "*.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range listing {
		if name := filepath.Base(path); !slices.Contains(expected, name) {
			if update {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				continue
			}
			t.Errorf("schemas/%s describes no document a command writes: remove it, or add its kind to publishedDocuments", name)
		}
	}
}
