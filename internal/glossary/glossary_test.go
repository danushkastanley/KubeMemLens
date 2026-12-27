package glossary

import (
	"encoding/json"
	"testing"
)

// The kernel's limit, the Pod cgroup's limit and the limits Kubernetes was
// asked for or has applied all end in "limit.bytes". Giving one the definition
// of another would tell a reader that a configured value is enforced, or the
// reverse, so each must resolve to its own entry and an unknown one to none.
func TestLimitsOfDifferentKindsNeverShareADefinition(t *testing.T) {
	seen := map[string][]string{}
	for _, path := range [][]string{
		{"explanation", "memory", "limit", "bytes"},
		{"explanation", "podCgroup", "limit", "bytes"},
		{"kubernetes", "effectiveResources", "limit", "bytes"},
		{"kubernetes", "resources", "configured", "limit", "bytes"},
		{"kubernetes", "resources", "applied", "limit", "bytes"},
		{"containers", "configuredResources", "limit", "bytes"},
	} {
		key, ok := Lookup(path)
		if !ok {
			t.Fatalf("%v has no definition", path)
		}
		if other, duplicate := seen[key]; duplicate {
			t.Fatalf("%v and %v share the definition %q", path, other, key)
		}
		seen[key] = path
	}
	if key, ok := Lookup([]string{"somethingNew", "limit", "bytes"}); ok {
		t.Fatalf("an unknown limit was given the definition %q", key)
	}
}

// Full detail adds at most the whole glossary to a document. It is read by
// agents with a context budget, so it has to stay a small part of one.
// The budget was 16 KiB until ADR 0041, whose owner decision 6 raised it to
// 24 KiB so the CPU throttling numbers could be defined.
func TestWholeGlossaryStaysUnderTwentyFourKibibytes(t *testing.T) {
	encoded, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if limit := 24 << 10; len(encoded) > limit {
		t.Fatalf("glossary is %d bytes, over the %d-byte budget; shorten entries before adding more", len(encoded), limit)
	}
	t.Logf("glossary: %d entries, %d bytes", len(entries), len(encoded))
}
