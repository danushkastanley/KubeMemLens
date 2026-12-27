package cost

import (
	"fmt"
	"math/big"
	"time"
)

// HoursPerMonth is the month every amount is priced over.
const HoursPerMonth = 730

const (
	bytesPerGiB = 1 << 30
	// shortWindow is the age under which a peak says little.
	shortWindow = 24 * time.Hour
)

// Caveat codes. Each limits how far an amount can be trusted.
const (
	PeakWindowShort   = "peak-window-short"
	PeakWindowUnknown = "peak-window-unknown"
	RequestNotSet     = "request-not-set"
	PeakUnavailable   = "peak-unavailable"
	ReplicasDiffer    = "replicas-differ"
)

// Container is what is priced for one container.
type Container struct {
	MemoryRequestBytes uint64
	MemoryRequestKnown bool
	PeakBytes          uint64
	PeakKnown          bool
	CPURequestMillis   int64
	CPURequestKnown    bool
}

// Input is the observed state of one Pod or of a workload's Pods.
type Input struct {
	Containers []Container
	// Pods is the number of Pods the containers belong to. More than one
	// means a workload, summed over the replicas observed now.
	Pods int
	// StartedAt is when the youngest container started, where known.
	StartedAt time.Time
	Now       time.Time
}

// Amount is a quantity of memory and its price for a month.
type Amount struct {
	Bytes    uint64 `json:"bytes"`
	PerMonth string `json:"perMonth"`
}

// Memory prices the memory request, the peak since the containers started,
// and the part of each request above that container's peak.
type Memory struct {
	PricePerGiBMonth string `json:"pricePerGiBMonth"`
	Requested        Amount `json:"requested"`
	// Peak and RequestedAbovePeak are absent when no container has both a
	// request and a peak reading. RequestedAbovePeak is the sum, over those
	// containers, of the request less the peak where the request is larger.
	Peak               *Amount    `json:"peak,omitempty"`
	RequestedAbovePeak *Amount    `json:"requestedAbovePeak,omitempty"`
	PeakSince          *time.Time `json:"peakSince,omitempty"`
	// ContainersWithPeak is how many containers Peak and RequestedAbovePeak
	// cover: those with both a request and a peak reading.
	ContainersWithPeak       int `json:"containersWithPeak"`
	ContainersWithoutRequest int `json:"containersWithoutRequest,omitempty"`
	ContainersWithoutPeak    int `json:"containersWithoutPeak,omitempty"`
}

// CPU prices the CPU request. CPU use is not priced: the evidence holds CPU
// time over one scan interval only.
type CPU struct {
	PricePerCoreMonth        string `json:"pricePerCoreMonth"`
	RequestedMillis          int64  `json:"requestedMillis"`
	RequestedPerMonth        string `json:"requestedPerMonth"`
	ContainersWithoutRequest int    `json:"containersWithoutRequest,omitempty"`
}

// Caveat is a limit on the block, as a stable code and a sentence.
type Caveat struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// Block is the cost section of a recommendation.
type Block struct {
	Currency      string `json:"currency"`
	HoursPerMonth int    `json:"hoursPerMonth"`
	// Pods is set for a workload: the replicas the amounts are summed over.
	Pods    int      `json:"pods,omitempty"`
	Memory  Memory   `json:"memory"`
	CPU     *CPU     `json:"cpu,omitempty"`
	Caveats []Caveat `json:"caveats,omitempty"`
}

// Estimate prices the input. Requested sums every container that has a
// memory request. Peak and the request above peak cover only the containers
// that also have a peak reading, and the request above peak is worked out
// for each container before it is summed, so one container's spare request
// never hides another's peak above its request.
func Estimate(prices Prices, input Input) Block {
	block := Block{Currency: prices.Currency, HoursPerMonth: HoursPerMonth,
		Memory: Memory{PricePerGiBMonth: formatMicros(prices.MemoryMicrosPerGiBMonth)}}
	if input.Pods > 1 {
		block.Pods = input.Pods
	}
	requested, peak, above := new(big.Int), new(big.Int), new(big.Int)
	var cpuMillis int64
	var cpuMissing int
	for _, c := range input.Containers {
		if c.CPURequestKnown && c.CPURequestMillis > 0 {
			cpuMillis += c.CPURequestMillis
		} else {
			cpuMissing++
		}
		if !c.MemoryRequestKnown || c.MemoryRequestBytes == 0 {
			block.Memory.ContainersWithoutRequest++
			continue
		}
		requested.Add(requested, new(big.Int).SetUint64(c.MemoryRequestBytes))
		if !c.PeakKnown {
			block.Memory.ContainersWithoutPeak++
			continue
		}
		block.Memory.ContainersWithPeak++
		peak.Add(peak, new(big.Int).SetUint64(c.PeakBytes))
		if c.MemoryRequestBytes > c.PeakBytes {
			above.Add(above, new(big.Int).SetUint64(c.MemoryRequestBytes-c.PeakBytes))
		}
	}
	price := big.NewInt(prices.MemoryMicrosPerGiBMonth)
	block.Memory.Requested = amount(requested, price)
	if block.Memory.ContainersWithPeak > 0 {
		peakAmount, aboveAmount := amount(peak, price), amount(above, price)
		block.Memory.Peak, block.Memory.RequestedAbovePeak = &peakAmount, &aboveAmount
		switch {
		case input.StartedAt.IsZero() || input.StartedAt.After(input.Now):
			block.Caveats = append(block.Caveats, Caveat{PeakWindowUnknown, "When the containers started could not be read, so the period the peak covers is not known."})
		default:
			since := input.StartedAt.UTC()
			block.Memory.PeakSince = &since
			if input.Now.Sub(since) < shortWindow {
				block.Caveats = append(block.Caveats, Caveat{PeakWindowShort, "The youngest container started under 24 hours ago, so the peak covers less than a day."})
			}
		}
	}
	if n := block.Memory.ContainersWithoutRequest; n > 0 {
		block.Caveats = append(block.Caveats, Caveat{RequestNotSet, fmt.Sprintf("%s no memory request, so nothing is priced for %s.", containers(n, "has", "have"), pronoun(n))})
	}
	if n := block.Memory.ContainersWithoutPeak; n > 0 {
		block.Caveats = append(block.Caveats, Caveat{PeakUnavailable, fmt.Sprintf("%s no peak reading, so %s left out of the peak and of the request above peak.", containers(n, "has", "have"), verb(n))})
	}
	if input.Pods > 1 {
		block.Caveats = append(block.Caveats, Caveat{ReplicasDiffer, fmt.Sprintf("Amounts are summed over the %d Pods observed now, not averaged over the month.", input.Pods)})
	}
	if prices.CPUKnown {
		micros := new(big.Int).Mul(big.NewInt(cpuMillis), big.NewInt(prices.CPUMicrosPerCoreMonth))
		block.CPU = &CPU{PricePerCoreMonth: formatMicros(prices.CPUMicrosPerCoreMonth), RequestedMillis: cpuMillis,
			RequestedPerMonth: cents(micros, big.NewInt(1000)), ContainersWithoutRequest: cpuMissing}
	}
	return block
}

func amount(bytes, microsPerGiB *big.Int) Amount {
	return Amount{Bytes: bytes.Uint64(), PerMonth: cents(new(big.Int).Mul(bytes, microsPerGiB), big.NewInt(bytesPerGiB))}
}

// cents turns micros/divisor into a decimal with two places, rounded half up.
func cents(micros, divisor *big.Int) string {
	// One cent is 10,000 micros.
	denominator := new(big.Int).Mul(divisor, big.NewInt(10_000))
	numerator := new(big.Int).Mul(micros, big.NewInt(2))
	numerator.Add(numerator, denominator)
	quotient := numerator.Div(numerator, new(big.Int).Mul(denominator, big.NewInt(2)))
	whole, fraction := new(big.Int).DivMod(quotient, big.NewInt(100), new(big.Int))
	return fmt.Sprintf("%s.%02d", whole.String(), fraction.Int64())
}

func containers(n int, singular, plural string) string {
	if n == 1 {
		return "1 container " + singular
	}
	return fmt.Sprintf("%d containers %s", n, plural)
}

func pronoun(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

func verb(n int) string {
	if n == 1 {
		return "it is"
	}
	return "they are"
}
