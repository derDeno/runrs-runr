package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/webui"
)

func (m *managedServer) discoverKVM(ctx context.Context, root string) (provider.Catalog, error) {
	if root == "" {
		return provider.Catalog{}, errLocalCheck
	}
	if m.kvmCatalog != nil {
		return m.kvmCatalog(ctx, root)
	}
	return libvirt.Discover(ctx, root)
}

func (m *managedServer) providerInventory(w http.ResponseWriter, r *http.Request) error {
	kind, name := value(r, "kind"), value(r, "name")
	allowed := " action csrf revision infra_revision version kind name "
	switch kind {
	case "proxmox":
		allowed += "endpoint token_id token ca system_ca "
	case "libvirt":
		allowed += "remote "
	default:
		return errVMInvalid
	}
	for key, vals := range r.PostForm {
		if key == "" || strings.ContainsAny(key, " \t\r\n") || !strings.Contains(allowed, " "+key+" ") || len(vals) != 1 {
			return errVMInvalid
		}
	}
	old := m.config.Providers[name]
	if revision(r) != m.revision || numberField(r, "infra_revision") != m.config.InfraRevision || numberField(r, "version") != old.Revision || old.Locked || name != "" && (old.Name != name || (kind == "libvirt") != (old.Kind == "libvirt")) {
		return errVMConflict
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	var result provider.Catalog
	err := m.externalVMCall(func() error {
		var err error
		if kind == "libvirt" {
			remote := value(r, "remote")
			if old.Name != "" && (remote != old.Remote || !old.validKVM()) {
				return errVMConflict
			}
			if remote == "" {
				result, err = m.discoverKVM(ctx, localRoot())
				return err
			}
			target, ok := kvmRemotes()[remote]
			if !ok || old.Name != "" && old.RemotePin != target.pin {
				return errVMConflict
			}
			reply, e := target.invoke(ctx, helperRequest{Action: "catalog", Machine: libvirt.Config{Directory: target.Root, Node: target.Node}})
			if e != nil || reply.Catalog == nil {
				return errLocalCheck
			}
			for _, p := range reply.Catalog.Targets {
				if p.Node != target.Node {
					return errLocalCheck
				}
			}
			result = *reply.Catalog
			return nil
		}
		endpoint, id, secret, ca := value(r, "endpoint"), value(r, "token_id"), value(r, "token"), value(r, "ca")
		if ca == "" && value(r, "system_ca") != "yes" {
			ca = old.CA
		}
		if strings.Contains(ca, "PRIVATE KEY") {
			return errVMInvalid
		}
		var client *proxmox.Client
		if secret == "" {
			if old.SecretRef == "" || endpoint != old.Endpoint || id != old.TokenID || ca != old.CA {
				return errVMInvalid
			}
			client, err = old.client(m.data)
		} else {
			client, err = proxmox.New(endpoint, id, secret, byteOrNil(ca))
		}
		if err != nil {
			return errVMCheck
		}
		defer client.Close()
		result, err = client.Discover(ctx)
		return err
	})
	if err != nil {
		return errVMCheck
	}
	if revision(r) != m.revision || numberField(r, "infra_revision") != m.config.InfraRevision {
		return errVMConflict
	}
	w.Header().Set("Cache-Control", "no-store")
	webui.JSON(w, http.StatusOK, result)
	return nil
}
