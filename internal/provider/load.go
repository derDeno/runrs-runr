package provider

import "math"

// NodeLoad describes the entire host, including workloads outside our pools.
type NodeLoad struct {
	CPUs, TotalMiB, FreeMiB int
	CPUPercent              float64
}

func (l NodeLoad) Valid() bool {
	return l.CPUs > 0 && l.CPUs <= 1<<20 && l.TotalMiB > 0 && l.TotalMiB <= 1<<40 && l.FreeMiB >= 0 && l.FreeMiB <= l.TotalMiB && !math.IsNaN(l.CPUPercent) && l.CPUPercent >= 0 && l.CPUPercent <= 100
}
