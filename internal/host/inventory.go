package host

import (
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
)

// The header keeps inventory optional in both directions of the v2 protocol.
const inventoryHeader = "X-Runrs-Runr-Inventory"
const inventoryHeaderLimit = 8192

const inventoryInterval = 30 * time.Second

type Inventory struct {
	Agent   buildinfo.Info         `json:"agent"`
	Runners map[string]RunnerBuild `json:"runners,omitempty"`
}

type RunnerBuild struct {
	contract     string
	Image        string         `json:"image,omitempty"`
	ImageID      string         `json:"image_id,omitempty"`
	ImageBuild   buildinfo.Info `json:"image_build,omitzero"`
	GitHubRunner string         `json:"github_runner,omitempty"`
}

func readInventory(header string) *Inventory {
	if len(header) == 0 || len(header) > inventoryHeaderLimit {
		return nil
	}
	data, err := base64.RawStdEncoding.DecodeString(header)
	if err != nil {
		return nil
	}
	var inventory Inventory
	if err := json.Unmarshal(data, &inventory); err != nil {
		return nil
	}
	return &inventory
}
