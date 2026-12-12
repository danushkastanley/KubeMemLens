// Package schemas holds the published JSON Schema (draft 2020-12) for every
// output document: one file per document kind and data schema version
// (ADR 0034, roadmap item A3). The files are generated from the document
// types and embedded in the binary, so a release can print the contract it
// was built with.
package schemas

import (
	"embed"
	"slices"
	"strconv"
	"strings"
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

// Versions returns the data schema versions published for a kind, lowest
// first. The numbers are not one history: a kind can have a version for deep
// evidence and another for restricted evidence.
func Versions(kind string) []int {
	var versions []int
	for _, entry := range List() {
		if entry.Kind == kind {
			versions = append(versions, entry.SchemaVersion)
		}
	}
	return versions
}
