// Package cost prices observed memory and CPU amounts from prices the
// operator supplies in a local file (ADR 0043). It makes no network call and
// never fetches or converts a price.
package cost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	// PricesAPIVersion and PricesKind identify a price file.
	PricesAPIVersion = "memlens.kubememlens.io/v1"
	PricesKind       = "Prices"
	// MaxPriceFileBytes bounds the file read from disk.
	MaxPriceFileBytes = 64 << 10

	maxIntegerDigits  = 12
	maxFractionDigits = 6
	microsPerUnit     = 1_000_000
)

// Prices is a validated price file. Amounts are held in millionths of the
// currency unit, so no binary rounding reaches the output.
type Prices struct {
	Currency string
	// MemoryMicrosPerGiBMonth prices one GiB of memory for one month.
	MemoryMicrosPerGiBMonth int64
	// CPUMicrosPerCoreMonth prices one CPU core for one month; CPUKnown is
	// false when the file gives no CPU price.
	CPUMicrosPerCoreMonth int64
	CPUKnown              bool
}

type priceFile struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Currency   string `json:"currency"`
	Memory     *struct {
		PerGiBMonth *string `json:"perGiBMonth"`
	} `json:"memory"`
	CPU *struct {
		PerCoreMonth *string `json:"perCoreMonth"`
	} `json:"cpu"`
}

// LoadPrices reads and validates the price file at path. The path must name
// a regular file of at most MaxPriceFileBytes.
func LoadPrices(path string) (Prices, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Prices{}, fmt.Errorf("price file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Prices{}, errors.New("price file: not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return Prices{}, fmt.Errorf("price file: %w", err)
	}
	defer file.Close()
	// One byte over the limit is read so that ParsePrices can refuse a file
	// that is too large, whatever its size was when it was opened.
	data, err := io.ReadAll(io.LimitReader(file, MaxPriceFileBytes+1))
	if err != nil {
		return Prices{}, fmt.Errorf("price file: %w", err)
	}
	return ParsePrices(data)
}

// ParsePrices validates the contents of a price file.
func ParsePrices(data []byte) (Prices, error) {
	if len(data) > MaxPriceFileBytes {
		return Prices{}, fmt.Errorf("price file: larger than %d bytes", MaxPriceFileBytes)
	}
	// The YAML is turned into JSON first so that an unquoted price stays a
	// number and is refused below. Read straight into a string it would be
	// accepted after passing through a float, which can change its digits.
	document, err := yaml.YAMLToJSONStrict(data)
	if err != nil {
		return Prices{}, fmt.Errorf("price file: %s", firstLine(err.Error()))
	}
	var file priceFile
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return Prices{}, fmt.Errorf("price file: %s; prices are quoted decimal strings such as \"3.20\"", firstLine(err.Error()))
	}
	if file.APIVersion != PricesAPIVersion || file.Kind != PricesKind {
		return Prices{}, fmt.Errorf("price file: want apiVersion %s and kind %s", PricesAPIVersion, PricesKind)
	}
	if !validCurrency(file.Currency) {
		return Prices{}, errors.New("price file: currency must be three upper-case letters, such as USD")
	}
	if file.Memory == nil || file.Memory.PerGiBMonth == nil {
		return Prices{}, errors.New("price file: memory.perGiBMonth is required")
	}
	prices := Prices{Currency: file.Currency}
	if prices.MemoryMicrosPerGiBMonth, err = parseDecimal(*file.Memory.PerGiBMonth); err != nil {
		return Prices{}, fmt.Errorf("price file: memory.perGiBMonth: %w", err)
	}
	if file.CPU != nil {
		if file.CPU.PerCoreMonth == nil {
			return Prices{}, errors.New("price file: cpu.perCoreMonth is required when cpu is present")
		}
		if prices.CPUMicrosPerCoreMonth, err = parseDecimal(*file.CPU.PerCoreMonth); err != nil {
			return Prices{}, fmt.Errorf("price file: cpu.perCoreMonth: %w", err)
		}
		prices.CPUKnown = true
	}
	return prices, nil
}

func validCurrency(value string) bool {
	if len(value) != 3 {
		return false
	}
	for _, c := range []byte(value) {
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return true
}

// parseDecimal reads a non-negative decimal with at most 12 integer digits
// and 6 fraction digits into millionths. It accepts no sign, exponent,
// separator or surrounding space.
func parseDecimal(value string) (int64, error) {
	whole, fraction, hasPoint := strings.Cut(value, ".")
	if whole == "" || len(whole) > maxIntegerDigits || (hasPoint && (fraction == "" || len(fraction) > maxFractionDigits)) {
		return 0, errors.New("want a decimal such as 3.20, with at most 12 digits before the point and 6 after")
	}
	var micros int64
	for _, c := range []byte(whole) {
		if c < '0' || c > '9' {
			return 0, errors.New("want digits and at most one decimal point")
		}
		micros = micros*10 + int64(c-'0')
	}
	scale := int64(microsPerUnit)
	micros *= scale
	for _, c := range []byte(fraction) {
		if c < '0' || c > '9' {
			return 0, errors.New("want digits and at most one decimal point")
		}
		scale /= 10
		micros += int64(c-'0') * scale
	}
	return micros, nil
}

// formatMicros writes millionths as the shortest decimal that keeps at least
// two fraction digits: 3200000 is "3.20", 1234567 is "1.234567".
func formatMicros(micros int64) string {
	text := fmt.Sprintf("%d.%06d", micros/microsPerUnit, micros%microsPerUnit)
	for strings.HasSuffix(text, "0") && len(text)-strings.IndexByte(text, '.') > 3 {
		text = text[:len(text)-1]
	}
	return text
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
