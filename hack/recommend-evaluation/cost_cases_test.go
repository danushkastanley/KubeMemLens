package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func costFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/cost-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func costReportFor(t *testing.T, raw []byte) CostReport {
	t.Helper()
	corpus, err := loadCostCorpus(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("the cost cases did not load: %v", err)
	}
	report, err := evaluateCost(corpus)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// A label that disagrees with the estimate fails its case and the whole
// evaluation, and the result names the field.
func TestCostGateFailsOnAWrongLabel(t *testing.T) {
	for field, change := range map[string][2]string{
		"requested": {`"requested": {"bytes": 2147483648, "perMonth": "6.40"},
        "peak": {"bytes": 805306368`, `"requested": {"bytes": 2147483648, "perMonth": "6.41"},
        "peak": {"bytes": 805306368`},
		"requestedAbovePeak": {`"perMonth": "2.89"`, `"perMonth": "2.88"`},
		"peakSince": {`"peakSinceKnown": true,
        "caveats": ["peak-window-short"]`, `"peakSinceKnown": false,
        "caveats": ["peak-window-short"]`},
		"cpu":     {`"requestedPerMonth": "6.25"`, `"requestedPerMonth": "6.24"`},
		"caveats": {`"caveats": ["peak-window-unknown"]`, `"caveats": ["peak-window-short"]`},
	} {
		raw := costFixture(t)
		if bytes.Count(raw, []byte(change[0])) != 1 {
			t.Fatalf("%s: the fixture no longer holds the text this test changes", field)
		}
		changed := bytes.Replace(raw, []byte(change[0]), []byte(change[1]), 1)
		report := costReportFor(t, changed)
		named := false
		for _, result := range report.Cases {
			for _, difference := range result.Differences {
				named = named || (difference == field && !result.Passed)
			}
		}
		if report.Passed || !named {
			t.Errorf("a wrong %s label: passed=%t, cases %+v", field, report.Passed, report.Cases)
		}
		var output bytes.Buffer
		corpus, pins := mustRead(t, "testdata/corpus-v1.json"), mustRead(t, "testdata/copy-v1.json")
		if err := runWithCost(bytes.NewReader(corpus), bytes.NewReader(pins), bytes.NewReader(changed), &output); err == nil {
			t.Errorf("a wrong %s label: the evaluation command passed", field)
		}
		var whole Report
		if json.Unmarshal(output.Bytes(), &whole) != nil || whole.Passed || whole.Cost == nil {
			t.Errorf("a wrong %s label: the report does not carry the failed cost section", field)
		}
	}
}

// Every caveat the estimate can give must be labelled by a case, so a caveat
// cannot lose its only case unnoticed.
func TestCostGateNeedsACaseForEveryCaveat(t *testing.T) {
	var corpus CostCorpus
	if err := json.Unmarshal(costFixture(t), &corpus); err != nil {
		t.Fatal(err)
	}
	kept := corpus.Cases[:0]
	for _, c := range corpus.Cases {
		if c.ID != "cost-workload-replicas" {
			kept = append(kept, c)
		}
	}
	report, err := evaluateCost(CostCorpus{SchemaVersion: 1, Cases: kept})
	if err != nil || report.Passed || len(report.MissingCaveats) != 1 || report.MissingCaveats[0] != "replicas-differ" {
		t.Fatalf("without the replicas case: passed=%t missing=%v err=%v", report.Passed, report.MissingCaveats, err)
	}
}

func TestCostCasesRefuseMalformedInput(t *testing.T) {
	valid := string(costFixture(t))
	for name, raw := range map[string]string{
		"a duplicated key":                      strings.Replace(valid, `"pods": 1,`, `"pods": 1, "Pods": 1,`, 1),
		"an unknown field":                      strings.Replace(valid, `"pods": 1,`, `"pods": 1, "note": "x",`, 1),
		"more Pods than containers":             strings.Replace(valid, `"pods": 1,`, `"pods": 2,`, 1),
		"an amount with three places":           strings.Replace(valid, `"perMonth": "6.40"`, `"perMonth": "6.400"`, 1),
		"an unknown caveat":                     strings.Replace(valid, `"caveats": ["request-not-set"]`, `"caveats": ["made-up"]`, 1),
		"a caveat named twice":                  strings.Replace(valid, `"caveats": ["request-not-set"]`, `"caveats": ["request-not-set", "request-not-set"]`, 1),
		"a peak without its request above peak": strings.Replace(valid, `"requestedAbovePeak": {"bytes": 0, "perMonth": "0.00"},`, ``, 1),
		"an id outside the family":              strings.Replace(valid, `"id": "cost-no-peak"`, `"id": "memory-no-peak"`, 1),
		"a second document":                     valid + "{}",
		"no cases":                              `{"schemaVersion": 1, "cases": []}`,
		"another schema version":                strings.Replace(valid, `"schemaVersion": 1`, `"schemaVersion": 2`, 1),
	} {
		if raw == valid {
			t.Fatalf("%s: the fixture no longer holds the text this test changes", name)
		}
		if _, err := loadCostCorpus(strings.NewReader(raw)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := loadCostCorpus(strings.NewReader(valid + strings.Repeat(" ", 64<<10))); err == nil {
		t.Error("a file over the size bound was accepted")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
