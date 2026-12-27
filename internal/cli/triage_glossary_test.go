package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/glossary"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// Numbers that count or order things and carry no memory meaning to misread.
// Every other number in the output needs a glossary entry.
var numbersWithoutADefinition = map[string]string{
	"schemaVersion":               "document version",
	"rank":                        "position in the list",
	"affected.pods":               "count of Pods",
	"affected.of":                 "count of Pods",
	"summary.podsSeen":            "count of Pods",
	"summary.podsWithFindings":    "count of Pods",
	"summary.podsStale":           "count of Pods",
	"summary.podsPartial":         "count of Pods",
	"namespaces.findings":         "count of findings",
	"removed.podsNotListed":       "count of Pods",
	"nodePressure.nodesNotListed": "count of Nodes",
	"generation":                  "Kubernetes object generation",
	"observedGeneration":          "Kubernetes object generation",
}

// An agent misreads a number it is given no meaning for: file cache becomes a
// leak, working set becomes RSS. So a numeric field added to triage output, or
// to the explanation document that full detail embeds, must come with a
// definition (issue 456).
func TestEveryNumberInTriageAndExplanationOutputHasADefinition(t *testing.T) {
	var paths [][]string
	numericPaths(reflect.TypeOf(triage.Report{}), nil, &paths)
	if len(paths) < 50 {
		t.Fatalf("found only %d numeric fields; the walk no longer reaches the explanation document", len(paths))
	}
	for _, path := range paths {
		if _, ok := glossary.Lookup(path); ok {
			continue
		}
		if exempt(path) {
			continue
		}
		t.Errorf("data.%s is a number with no glossary entry; define it in internal/glossary or list it in numbersWithoutADefinition with the reason", strings.Join(path, "."))
	}
}

func exempt(path []string) bool {
	for start := range path {
		if _, ok := numbersWithoutADefinition[strings.Join(path[start:], ".")]; ok {
			return true
		}
	}
	return false
}

// numericPaths lists the JSON path of every numeric field a type can emit.
// Map values are skipped: their keys are data, not field names.
func numericPaths(t reflect.Type, path []string, out *[][]string) {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		numericPaths(t.Elem(), path, out)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		*out = append(*out, append([]string{}, path...))
	case reflect.Struct:
		if t == reflect.TypeOf(time.Time{}) {
			return
		}
		for index := range t.NumField() {
			field := t.Field(index)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if !field.IsExported() || name == "-" {
				continue
			}
			fieldType := field.Type
			if field.Name == "Explanation" && fieldType.Kind() == reflect.Interface {
				// --detail full puts the explanation document here.
				fieldType = reflect.TypeOf(explanationDocument{})
			}
			if field.Anonymous && name == "" {
				numericPaths(fieldType, path, out)
				continue
			}
			numericPaths(fieldType, append(path[:len(path):len(path)], name), out)
		}
	}
}

// The glossary travels with full detail only, and defines the fields that
// document carries and no others: a deep document has no working set, so it
// must not explain one.
func TestTriageFullDetailDefinesTheFieldsItCarriesAndSummaryDefinesNone(t *testing.T) {
	captured := time.Date(2025, time.June, 3, 14, 0, 0, 0, time.UTC)
	pod := api.PodSnapshot{Namespace: "payments", PodName: "worker-0", PodUID: "uid-worker-0", NodeName: "node-a", CapturedAt: captured,
		Freshness: api.EvidenceFreshnessFresh, Memory: model.MemoryBreakdown{TotalBytes: 60 << 20, AnonBytes: 50 << 20},
		Context: api.PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationFinishedAt: captured.Add(-2 * time.Minute)}}
	encoded, err := json.Marshal(api.IncidentBundle{SchemaVersion: 1, CapturedAt: captured, ToolVersion: "fixture", Pods: []api.PodSnapshot{pod}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "incident.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) map[string]glossary.Entry {
		t.Helper()
		var stdout bytes.Buffer
		command := newTriageCommand(func() client.Options { return client.Options{} })
		command.SetOut(&stdout)
		command.SetArgs(append([]string{"--from", path, "-o", "json"}, args...))
		if err := command.Execute(); err != nil {
			t.Fatalf("triage %v failed: %v", args, err)
		}
		var doc struct {
			Glossary map[string]glossary.Entry `json:"glossary"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
			t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout.String())
		}
		return doc.Glossary
	}

	if summary := run(); summary != nil {
		t.Fatalf("summary detail carries %d glossary entries, want none: the default document must stay small", len(summary))
	}
	full := run("--detail", "full")
	for _, key := range []string{"anonBytes", "fileCacheBytes", "memory.limit.bytes", "recentEvents.oomKill"} {
		if full[key].Definition == "" {
			t.Errorf("full detail carries %s without defining it; glossary keys: %v", key, reflect.ValueOf(full).MapKeys())
		}
	}
	for _, key := range []string{"workingSetBytes", "zswap.poolBytes"} {
		if _, defined := full[key]; defined {
			t.Errorf("full detail defines %s, which this document does not carry", key)
		}
	}
}
