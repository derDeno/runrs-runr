package proxmox

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
)

// GuestIdentity deliberately exposes neither arbitrary guest paths nor agent commands.
func (c *Client) GuestIdentity(ctx context.Context, p Preview, pinned Machine) (bootstrap.Identity, error) {
	var empty bootstrap.Identity
	if err := c.version(ctx, p); err != nil {
		return empty, err
	}
	if _, err := c.VerifyAction(ctx, p, pinned, "start"); err != nil {
		return empty, err
	}
	rights, err := c.guestRights(ctx, p.Target.VMID)
	if err != nil {
		return empty, err
	}
	_, read := rights[guestRead]
	_, write := rights["VM.GuestAgent.FileWrite"]
	_, full := rights["VM.GuestAgent.Unrestricted"]
	if !read || full || write {
		return empty, errors.New("guest bootstrap requires VM.GuestAgent.FileRead without unrestricted guest access")
	}
	var result struct {
		Content   string
		Bytes     *int `json:"bytes-read"`
		Truncated Flag
	}
	query := url.Values{"file": {bootstrap.File}, "count": {strconv.Itoa(bootstrap.MaxBytes + 1)}, "decode": {"0"}}
	if err := c.get(ctx, p.Target.path()+"/agent/file-read", query, &result); err != nil {
		return empty, err
	}
	if result.Truncated || len(result.Content) > base64.StdEncoding.EncodedLen(bootstrap.MaxBytes) {
		return empty, bootstrap.ErrIdentity
	}
	data, err := base64.StdEncoding.Strict().DecodeString(result.Content)
	if err != nil || result.Bytes != nil && *result.Bytes != len(data) {
		return empty, bootstrap.ErrIdentity
	}
	return bootstrap.Parse(data, strings.ToLower(pinned.UUID))
}

func (c *Client) guestRights(ctx context.Context, vmid int) (map[string]Flag, error) {
	path := "/vms/" + strconv.Itoa(vmid)
	var grants map[string]map[string]Flag
	if err := c.get(ctx, "/access/permissions", url.Values{"path": {path}}, &grants); err != nil {
		return nil, err
	}
	if grants[path] == nil {
		return nil, ErrResponse
	}
	return grants[path], nil
}

// GuestFilesLocked requires positive evidence that the token still sees the VM.
// Values describe propagation, including 0 for a non-propagating grant.
func (c *Client) GuestFilesLocked(ctx context.Context, vmid int) (bool, error) {
	rights, err := c.guestRights(ctx, vmid)
	if err != nil {
		return false, err
	}
	if _, ok := rights["VM.Audit"]; !ok {
		return false, errors.New("cannot establish guest permission scope")
	}
	for _, name := range []string{"VM.GuestAgent.FileRead", "VM.GuestAgent.FileWrite", "VM.GuestAgent.Unrestricted"} {
		if _, ok := rights[name]; ok {
			return false, nil
		}
	}
	return true, nil
}
