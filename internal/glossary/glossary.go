// Package glossary says what each number in structured output means and what
// it does not prove, so that the meaning travels with the data (roadmap item
// A8, issue 456). The text is static: it never contains a value from a
// cluster.
package glossary

import (
	"encoding/json"
	"maps"
	"strings"
)

// Entry defines one field. DoesNotProve names the wrong conclusion the number
// is most often used for. OTel names the OpenTelemetry metrics with the same
// definition, when there are any.
type Entry struct {
	Definition   string `json:"definition"`
	DoesNotProve string `json:"doesNotProve,omitempty"`
	Source       string `json:"source"`
	OTel         string `json:"otel,omitempty"`
}

// All returns every entry, keyed as in Lookup.
func All() map[string]Entry {
	return maps.Clone(entries)
}

// Lookup finds the entry for a field by its JSON path. A key is a field name,
// or a dotted path ending in one where the bare name would be ambiguous: the
// kernel's limit and the configured limit are both "limit.bytes". The longest
// key that ends the path wins.
func Lookup(path []string) (string, bool) {
	for start := range path {
		key := strings.Join(path[start:], ".")
		if _, ok := entries[key]; ok {
			return key, true
		}
	}
	return "", false
}

// For returns the entries for the fields present in a document, keyed as in
// Lookup. A field the document leaves out has no entry.
func For(document any) (map[string]Entry, error) {
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return nil, err
	}
	found := map[string]Entry{}
	collect(decoded, nil, found)
	return found, nil
}

func collect(value any, path []string, found map[string]Entry) {
	switch typed := value.(type) {
	case map[string]any:
		for name, member := range typed {
			// The full slice expression stops siblings sharing one backing array.
			next := append(path[:len(path):len(path)], name)
			if key, ok := Lookup(next); ok {
				found[key] = entries[key]
			}
			collect(member, next, found)
		}
	case []any:
		for _, member := range typed {
			collect(member, path, found)
		}
	}
}
