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
	CacheSupported bool                   `json:"cache_supported,omitempty"`
	CacheOrigin    string                 `json:"cache_origin,omitempty"`
	CacheFallback  bool                   `json:"cache_fallback,omitempty"`
	UniversalLinux bool                   `json:"universal_linux,omitempty"`
	Agent          buildinfo.Info         `json:"agent"`
	Update         *UpdateReport          `json:"update,omitempty"`
	Runners        map[string]RunnerBuild `json:"runners,omitempty"`
}

// Only agents explicitly started with self-updates enabled advertise this.
type UpdateReport struct {
	ID     string `json:"id,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

type RunnerBuild struct {
	contract     string
	sudo         bool
	universal    bool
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
