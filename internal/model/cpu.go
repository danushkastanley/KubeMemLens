package model

// CPU is a cgroup's CPU quota and throttling, read from cpu.max and cpu.stat
// on cgroup v2 (ADR 0041). The counters are cumulative since the cgroup was
// created. A value that was not read is not known; it is never zero by
// default.
type CPU struct {
	// Known is true when cpu.max was read.
	Known bool `json:"known"`
	// QuotaMicros is the CPU time the cgroup may use in each period, and
	// PeriodMicros the period. With Unlimited there is no quota.
	QuotaMicros  uint64 `json:"quotaMicros,omitempty"`
	PeriodMicros uint64 `json:"periodMicros,omitempty"`
	Unlimited    bool   `json:"unlimited,omitempty"`

	// UsageKnown is true when cpu.stat was read.
	UsageKnown  bool   `json:"usageKnown,omitempty"`
	UsageMicros uint64 `json:"usageMicros,omitempty"`

	// ThrottlingKnown is true when cpu.stat carried the throttling counters,
	// which it does only with the cpu controller enabled for the cgroup.
	ThrottlingKnown  bool   `json:"throttlingKnown,omitempty"`
	Periods          uint64 `json:"periods,omitempty"`
	ThrottledPeriods uint64 `json:"throttledPeriods,omitempty"`
	ThrottledMicros  uint64 `json:"throttledMicros,omitempty"`

	// DeltaKnown is true when the deltas below compare this reading with an
	// earlier one of the same cgroup.
	DeltaKnown            bool   `json:"deltaKnown,omitempty"`
	UsageMicrosDelta      uint64 `json:"usageMicrosDelta,omitempty"`
	PeriodsDelta          uint64 `json:"periodsDelta,omitempty"`
	ThrottledPeriodsDelta uint64 `json:"throttledPeriodsDelta,omitempty"`
	ThrottledMicrosDelta  uint64 `json:"throttledMicrosDelta,omitempty"`
}

// WithDeltas returns c with its deltas set from an earlier reading of the
// same cgroup. The deltas are not known when either reading lacks the
// throttling counters, or when a counter went backwards: the cgroup was
// created again and the two readings are not of the same one.
func (c CPU) WithDeltas(previous CPU) CPU {
	c.DeltaKnown, c.UsageMicrosDelta, c.PeriodsDelta, c.ThrottledPeriodsDelta, c.ThrottledMicrosDelta = false, 0, 0, 0, 0
	if !c.ThrottlingKnown || !previous.ThrottlingKnown || !c.UsageKnown || !previous.UsageKnown {
		return c
	}
	if c.Periods < previous.Periods || c.ThrottledPeriods < previous.ThrottledPeriods ||
		c.ThrottledMicros < previous.ThrottledMicros || c.UsageMicros < previous.UsageMicros {
		return c
	}
	c.DeltaKnown = true
	c.UsageMicrosDelta = c.UsageMicros - previous.UsageMicros
	c.PeriodsDelta = c.Periods - previous.Periods
	c.ThrottledPeriodsDelta = c.ThrottledPeriods - previous.ThrottledPeriods
	c.ThrottledMicrosDelta = c.ThrottledMicros - previous.ThrottledMicros
	return c
}

// ThrottledShare is the fraction of enforcement periods, between the two
// readings, in which the cgroup was throttled. It is not known without deltas
// or when no period elapsed.
func (c CPU) ThrottledShare() (float64, bool) {
	return share(c.ThrottledPeriodsDelta, c.PeriodsDelta, c.DeltaKnown)
}

// ThrottledShareSinceStart is the same fraction over the cgroup's lifetime.
func (c CPU) ThrottledShareSinceStart() (float64, bool) {
	return share(c.ThrottledPeriods, c.Periods, c.ThrottlingKnown)
}

func share(part, whole uint64, known bool) (float64, bool) {
	if !known || whole == 0 || part > whole {
		return 0, false
	}
	return float64(part) / float64(whole), true
}
