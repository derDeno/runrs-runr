package proxmox

import (
	"context"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// Use the same read-only inventory endpoint as the placement preview.
// Missing fields must not turn into zero utilization.
func (c *Client) NodeLoad(ctx context.Context, node string) (provider.NodeLoad, error) {
	var nodes []struct {
		Node, Status string
		MaxCPU       int
		MaxMem       int64
		Mem          *int64
		CPU          *float64
	}
	var load provider.NodeLoad
	if err := c.get(ctx, "/nodes", nil, &nodes); err != nil {
		return load, err
	}
	for _, n := range nodes {
		if n.Node != node {
			continue
		}
		if load.Valid() || n.Status != "online" || n.Mem == nil || n.CPU == nil || *n.Mem < 0 || *n.Mem > n.MaxMem {
			return provider.NodeLoad{}, provider.ErrUnknown
		}
		load = provider.NodeLoad{CPUs: n.MaxCPU, TotalMiB: int(n.MaxMem >> 20), FreeMiB: int((n.MaxMem - *n.Mem) >> 20), CPUPercent: *n.CPU * 100}
		if !load.Valid() {
			return provider.NodeLoad{}, provider.ErrUnknown
		}
	}
	if !load.Valid() {
		return provider.NodeLoad{}, provider.ErrUnknown
	}
	return load, nil
}
