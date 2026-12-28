package cost

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const validFile = "apiVersion: memlens.kubememlens.io/v1\nkind: Prices\ncurrency: USD\nmemory:\n  perGiBMonth: \"3.20\"\ncpu:\n  perCoreMonth: \"24\"\n"

func TestParsePricesReadsTheDocumentedFile(t *testing.T) {
	prices, err := ParsePrices([]byte(validFile))
	if err != nil {
		t.Fatal(err)
	}
	if prices != (Prices{Currency: "USD", MemoryMicrosPerGiBMonth: 3_200_000, CPUMicrosPerCoreMonth: 24_000_000, CPUKnown: true}) {
		t.Fatalf("prices = %+v", prices)
	}
	memoryOnly, err := ParsePrices([]byte(strings.Split(validFile, "cpu:")[0]))
	if err != nil || memoryOnly.CPUKnown || memoryOnly.CPUMicrosPerCoreMonth != 0 {
		t.Fatalf("a file with no CPU price = %+v, %v", memoryOnly, err)
	}
}

// Every way a price file can be wrong is refused, never read as zero or as
// a nearby valid price.
func TestParsePricesRefusesAnythingItCannotPriceExactly(t *testing.T) {
	edit := func(old, new string) string {
		if !strings.Contains(validFile, old) {
			t.Fatalf("fixture has no %q", old)
		}
		return strings.Replace(validFile, old, new, 1)
	}
	for name, file := range map[string]string{
		"an unquoted number":         edit(`"3.20"`, `3.20`),
		"a negative price":           edit(`"3.20"`, `"-3.20"`),
		"a plus sign":                edit(`"3.20"`, `"+3.20"`),
		"an exponent":                edit(`"3.20"`, `"3e2"`),
		"a thousands separator":      edit(`"3.20"`, `"3,200.00"`),
		"a currency symbol":          edit(`"3.20"`, `"$3.20"`),
		"surrounding space":          edit(`"3.20"`, `" 3.20"`),
		"no digits before the point": edit(`"3.20"`, `".20"`),
		"no digits after the point":  edit(`"3.20"`, `"3."`),
		"two points":                 edit(`"3.20"`, `"3.2.0"`),
		"seven decimal places":       edit(`"3.20"`, `"3.2000001"`),
		"thirteen integer digits":    edit(`"3.20"`, `"1234567890123"`),
		"an empty price":             edit(`"3.20"`, `""`),
		"a non-ASCII digit":          edit(`"3.20"`, `"٣.20"`),
		"a bad CPU price":            edit(`"24"`, `"24x"`),
		"cpu with no price":          edit("  perCoreMonth: \"24\"\n", "  {}\n"),
		"no memory price":            edit("  perGiBMonth: \"3.20\"\n", "  {}\n"),
		"no memory section":          edit("memory:\n  perGiBMonth: \"3.20\"\n", ""),
		"an unknown field":           edit("currency: USD\n", "currency: USD\nregion: eu\n"),
		"an unknown nested field":    edit("  perGiBMonth: \"3.20\"\n", "  perGiBMonth: \"3.20\"\n  perGBMonth: \"3\"\n"),
		"a duplicate key":            edit("currency: USD\n", "currency: USD\ncurrency: EUR\n"),
		"a lower-case currency":      edit("USD", "usd"),
		"a four-letter currency":     edit("USD", "USDT"),
		"no currency":                edit("currency: USD\n", ""),
		"another kind":               edit("kind: Prices", "kind: Price"),
		"another version":            edit("memlens.kubememlens.io/v1", "memlens.kubememlens.io/v2"),
		"not YAML":                   "\t{",
		"an empty file":              "",
		"a list":                     "- a\n",
	} {
		if prices, err := ParsePrices([]byte(file)); err == nil {
			t.Errorf("%s was accepted as %+v", name, prices)
		} else if !strings.HasPrefix(err.Error(), "price file: ") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: error %q does not name the price file on one line", name, err)
		}
	}
	if _, err := ParsePrices([]byte(validFile + "#" + strings.Repeat("x", MaxPriceFileBytes))); err == nil {
		t.Error("a file over the size limit was accepted")
	}
}

func TestLoadPricesReadsOnlyARegularFileWithinTheLimit(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "prices.yaml")
	if err := os.WriteFile(good, []byte(validFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if prices, err := LoadPrices(good); err != nil || prices.MemoryMicrosPerGiBMonth != 3_200_000 {
		t.Fatalf("LoadPrices = %+v, %v", prices, err)
	}
	big := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(big, []byte(validFile+"#"+strings.Repeat("x", MaxPriceFileBytes)), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ path, want string }{
		"a directory":       {dir, "price file: not a regular file"},
		"a missing file":    {filepath.Join(dir, "none.yaml"), "price file: "},
		"an oversized file": {big, "price file: larger than 65536 bytes"},
	} {
		if _, err := LoadPrices(tc.path); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}

// A price that parses is the number written: formatting it and parsing it
// again gives the same value, and it agrees with the digits read as an
// integer count of millionths.
func FuzzParsePrices(f *testing.F) {
	f.Add("3.20", "24")
	f.Add("0", "0.000001")
	f.Add("999999999999.999999", "1")
	f.Add("-1", "1e3")
	f.Add("٣", " 1")
	f.Fuzz(func(t *testing.T, memory, cpu string) {
		if strings.ContainsAny(memory+cpu, "\"\\\n\r") {
			t.Skip()
		}
		file := "apiVersion: memlens.kubememlens.io/v1\nkind: Prices\ncurrency: EUR\nmemory:\n  perGiBMonth: \"" + memory + "\"\ncpu:\n  perCoreMonth: \"" + cpu + "\"\n"
		prices, err := ParsePrices([]byte(file))
		if err != nil {
			return
		}
		for text, micros := range map[string]int64{memory: prices.MemoryMicrosPerGiBMonth, cpu: prices.CPUMicrosPerCoreMonth} {
			if micros < 0 {
				t.Fatalf("%q parsed as a negative price %d", text, micros)
			}
			whole, fraction, _ := strings.Cut(text, ".")
			want, convErr := strconv.ParseInt(whole+fraction+strings.Repeat("0", 6-len(fraction)), 10, 64)
			if convErr != nil || want != micros {
				t.Fatalf("%q parsed as %d, want %d (%v)", text, micros, want, convErr)
			}
			again, err := parseDecimal(formatMicros(micros))
			if err != nil || again != micros {
				t.Fatalf("%q: %d formats as %q, which parses as %d, %v", text, micros, formatMicros(micros), again, err)
			}
		}
	})
}

// "No network call anywhere in the cost path" (issue 313), checked from the
// source: the package may not import a package that can open a connection
// or start a process.
func TestCostPackageImportsNothingThatCanReachTheNetwork(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) < 2 {
		t.Fatalf("found %d source files, %v", len(files), err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			path := strings.Trim(spec.Path.Value, `"`)
			if path == "net" || strings.HasPrefix(path, "net/") || path == "os/exec" || path == "syscall" || strings.Contains(path, "k8s.io/client-go") {
				t.Errorf("%s imports %s; the cost package must not be able to make a network call", name, path)
			}
		}
	}
}
