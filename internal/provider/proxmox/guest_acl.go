package proxmox

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
)

// This custom role is reserved exclusively for this controller's bootstrap.
// The controller never edits roles or grants privileges to users or groups.
const GuestReadRole = "RunrsGuestRead"
const guestRead = "VM.GuestAgent.FileRead"

type GuestACL struct {
	manager, runner *Client
	vmid            int
}

func NewGuestACL(manager, runner *Client, vmid int) (GuestACL, error) {
	if manager == nil || runner == nil || vmid < 100 || vmid > 999999999 || manager.base != runner.base ||
		manager.trust != runner.trust || manager.token == runner.token {
		return GuestACL{}, provider.ErrInvalid
	}
	return GuestACL{manager, runner, vmid}, nil
}

func (a GuestACL) path() string { return "/vms/" + strconv.Itoa(a.vmid) }

func (a GuestACL) CheckRole(ctx context.Context) error {
	var roles []struct{ RoleID, Privs string }
	if err := a.manager.get(ctx, "/access/roles", nil, &roles); err != nil {
		return err
	}
	matches := 0
	for _, role := range roles {
		if role.RoleID == GuestReadRole {
			if role.Privs != guestRead {
				return provider.ErrPermission
			}
			matches++
		}
	}
	if matches != 1 {
		return provider.ErrPermission
	}
	return nil
}

// PVE filters /access/acl. An empty list alone cannot prove absence.
func (a GuestACL) present(ctx context.Context) (bool, error) {
	rights, err := a.manager.guestRights(ctx, a.vmid)
	if err != nil {
		return false, err
	}
	if _, ok := rights["Permissions.Modify"]; !ok {
		return false, provider.ErrPermission
	}
	var rows []struct {
		Path, Type, UGID, RoleID string
		Propagate                *Flag
	}
	if err := a.manager.get(ctx, "/access/acl", nil, &rows); err != nil {
		return false, err
	}
	found := false
	for _, row := range rows {
		if row.Path == a.path() && row.Type == "token" && row.UGID == a.runner.token && row.RoleID == GuestReadRole {
			if found || row.Propagate == nil || bool(*row.Propagate) {
				return false, provider.ErrConflict
			}
			found = true
		}
	}
	return found, nil
}

func (a GuestACL) update(ctx context.Context, remove bool) error {
	form := url.Values{"path": {a.path()}, "tokens": {a.runner.token}, "roles": {GuestReadRole}, "propagate": {"0"}}
	if remove {
		form.Set("delete", "1")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, a.manager.base+"/access/acl", strings.NewReader(form.Encode()))
	if err != nil {
		return provider.ErrInvalid
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return a.manager.send(req, nil)
}

// Grant requires a durable revocation intent before any external write.
func (a GuestACL) Grant(ctx context.Context, claim func() error) error {
	if claim == nil {
		return provider.ErrInvalid
	}
	if err := a.CheckRole(ctx); err != nil {
		return err
	}
	locked, err := a.runner.GuestFilesLocked(ctx, a.vmid)
	if err != nil {
		return err
	}
	if !locked {
		return provider.ErrConflict
	}
	exists, err := a.present(ctx)
	if err != nil {
		return err
	}
	if exists {
		return provider.ErrConflict
	}
	if err := claim(); err != nil {
		return err
	}
	if err := a.update(ctx, false); err != nil {
		return err
	}
	exists, err = a.present(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return provider.ErrPermission
	}
	rights, err := a.runner.guestRights(ctx, a.vmid)
	if err != nil {
		return err
	}
	read, ok := rights[guestRead]
	_, audit := rights["VM.Audit"]
	_, write := rights["VM.GuestAgent.FileWrite"]
	_, full := rights["VM.GuestAgent.Unrestricted"]
	if !ok || bool(read) || !audit || write || full {
		return provider.ErrPermission
	}
	return nil
}

// Revoke is only for previously journaled grants. Removal remains possible
// when the role definition changed after the grant.
func (a GuestACL) Revoke(ctx context.Context, started time.Time) error {
	exists, err := a.present(ctx)
	if err != nil {
		return err
	}
	// A canceled PUT may still be executing remotely. Keep the durable
	// intent if its first readback races an unacknowledged grant.
	if !exists && time.Since(started) < 75*time.Second {
		return provider.ErrUnknown
	}
	if exists {
		if err := a.update(ctx, true); err != nil {
			return err
		}
	}
	return a.CheckRemoved(ctx)
}

func (a GuestACL) CheckRemoved(ctx context.Context) error {
	exists, err := a.present(ctx)
	if err != nil {
		return err
	}
	if exists {
		return provider.ErrConflict
	}
	locked, err := a.runner.GuestFilesLocked(ctx, a.vmid)
	if err != nil {
		return err
	}
	if !locked {
		return provider.ErrPermission
	}
	return nil
}
