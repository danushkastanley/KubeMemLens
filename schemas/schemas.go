// Package schemas holds the published JSON Schema (draft 2020-12) for every
// output document: one file per document kind and data schema version
// (ADR 0034, roadmap item A3). The files are generated from the document
// types and embedded in the binary, so a release can print the contract it
// was built with.
package schemas

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

//go:embed *.schema.json
var files embed.FS

const suffix = ".schema.json"

// Envelope names the schema of the envelope alone, for a consumer that reads
// coverage, warnings and truncation without knowing the kind. Its version is
// the envelope's: output.kubememlens.io/v1.
const (
	Envelope        = "Envelope"
	EnvelopeVersion = 1
)

// Entry names one published schema.
type Entry struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schemaVersion"`
	File          string `json:"file"`
}

// FileName is the file a kind and data schema version are published in.
func FileName(kind string, schemaVersion int) string {
	return kind + ".v" + strconv.Itoa(schemaVersion) + suffix
}

// List returns every published schema, by kind and then by version.
func List() []Entry {
	listing, err := files.ReadDir(".")
	if err != nil {
		return nil
	}
	entries := make([]Entry, 0, len(listing))
	for _, file := range listing {
		kind, version, ok := strings.Cut(strings.TrimSuffix(file.Name(), suffix), ".v")
		number, err := strconv.Atoi(version)
		if !ok || err != nil {
			continue
		}
		entries = append(entries, Entry{Kind: kind, SchemaVersion: number, File: file.Name()})
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		if order := strings.Compare(a.Kind, b.Kind); order != 0 {
			return order
		}
		return a.SchemaVersion - b.SchemaVersion
	})
	return entries
}

// Read returns the schema for a kind and data schema version.
func Read(kind string, schemaVersion int) ([]byte, bool) {
	if strings.ContainsAny(kind, "/\\.") {
		return nil, false
	}
	content, err := files.ReadFile(FileName(kind, schemaVersion))
	return content, err == nil
}

// Latest returns the highest data schema version published for a kind.
func Latest(kind string) (int, bool) {
	latest, found := 0, false
	for _, entry := range List() {
		if entry.Kind == kind && entry.SchemaVersion >= latest {
			latest, found = entry.SchemaVersion, true
		}
	}
	return latest, found
}

// ErrNoSchema says a document's kind and data schema version are not published.
var ErrNoSchema = errors.New("no published schema")

// Validate checks one JSON output document against the schema published for
// its kind and data schema version. The error names the failing path.
func Validate(document []byte) error {
	var head struct {
		Kind string `json:"kind"`
		Data struct {
			SchemaVersion *int `json:"schemaVersion"`
		} `json:"data"`
	}
	if err := json.Unmarshal(document, &head); err != nil {
		return fmt.Errorf("not a JSON output document: %w", err)
	}
	if head.Kind == "" || head.Data.SchemaVersion == nil {
		return errors.New("an output document needs kind and data.schemaVersion")
	}
	if _, found := Read(head.Kind, *head.Data.SchemaVersion); !found || head.Kind == Envelope {
		return fmt.Errorf("%w for kind %s with data.schemaVersion %d", ErrNoSchema, head.Kind, *head.Data.SchemaVersion)
	}
	var instance any
	if err := json.Unmarshal(document, &instance); err != nil {
		return err
	}
	if err := validate(FileName(head.Kind, *head.Data.SchemaVersion), instance); err != nil {
		return fmt.Errorf("%s v%d: %w", head.Kind, *head.Data.SchemaVersion, err)
	}
	return nil
}

// ValidateEnvelope checks the envelope of a JSON output document of any
// kind, including a kind this binary does not know.
func ValidateEnvelope(document []byte) error {
	var instance any
	if err := json.Unmarshal(document, &instance); err != nil {
		return fmt.Errorf("not a JSON output document: %w", err)
	}
	return validate(FileName(Envelope, EnvelopeVersion), instance)
}

func validate(file string, instance any) error {
	content, err := files.ReadFile(file)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNoSchema, file)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(content, &schema); err != nil {
		return fmt.Errorf("published schema %s is not valid: %w", file, err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return fmt.Errorf("published schema %s does not resolve: %w", file, err)
	}
	return resolved.Validate(instance)
}
