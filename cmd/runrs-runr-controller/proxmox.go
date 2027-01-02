package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/state"
)

type bootstrapConfig struct{ Listen, CertFile, KeyFile string }

type pveConfig struct {
	automaticPool                        *pool.Config
	beforeWrite                          func() error
	Native                               scheduler.GuestConfig
	Bootstrap                            bootstrapConfig
	Endpoint, TokenID, TokenFile, CAFile string
	Target                               proxmox.Target
	Pilot                                proxmox.Pilot
}

func runProxmox(ctx context.Context, mode, path, data, approval string, w io.Writer) error {
	var cfg pveConfig
	file, err := os.Open(path)
	if err != nil {
		return errors.New("cannot open Proxmox check configuration")
	}
	defer file.Close()
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || dec.Decode(new(any)) != io.EOF || cfg.TokenFile == "" {
		return errors.New("invalid Proxmox check configuration")
	}
	read := func(name string) ([]byte, error) {
		if !filepath.IsAbs(name) {
			name = filepath.Join(filepath.Dir(path), name)
		}
		return os.ReadFile(name)
	}
	for _, name := range []*string{&cfg.Bootstrap.CertFile, &cfg.Bootstrap.KeyFile, &cfg.Native.GitHubConfig} {
		if *name != "" && !filepath.IsAbs(*name) {
			*name = filepath.Join(filepath.Dir(path), *name)
		}
	}
	token, err := read(cfg.TokenFile)
	if err != nil {
		return errors.New("cannot read Proxmox token file")
	}
	var ca []byte
	if cfg.CAFile != "" {
		ca, err = read(cfg.CAFile)
		if err != nil || len(ca) == 0 {
			return errors.New("cannot read Proxmox CA bundle")
		}
	}
	secret := strings.TrimSpace(string(token))
	client, err := proxmox.New(cfg.Endpoint, cfg.TokenID, secret, ca)
	if err != nil {
		return err
	}
	defer client.Close()
	timeout := 45 * time.Second
	if mode == "run" {
		timeout = 6 * time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var value any
	var checkErr error
	switch mode {
	case "check":
		report, err := client.Check(ctx, cfg.Target)
		checkErr = err
		result := struct {
			proxmox.Report
			OK    bool
			Error string `json:",omitempty"`
		}{Report: report, OK: checkErr == nil}
		if checkErr != nil {
			result.Error = checkErr.Error()
		}
		value = result
	case "preview":
		plan, err := client.Preview(ctx, cfg.Target, cfg.Pilot)
		if err != nil {
			return err
		}
		value = struct {
			Plan     proxmox.Preview
			Approval string
		}{plan, plan.Approval()}
	case "clone", "status", "configure", "resize", "start", "identify", "run", "reconcile", "stop", "force-stop", "delete":
		value, checkErr = runPilot(ctx, client, cfg, data, mode, approval)
		if value == nil {
			return checkErr
		}
	default:
		return provider.ErrInvalid
	}
	output, err := json.MarshalIndent(value, "", "  ")
	if err != nil || bytes.Contains(output, []byte(secret)) {
		return errors.New("cannot safely print Proxmox report")
	}
	if _, err := w.Write(append(output, '\n')); err != nil {
		return err
	}
	return checkErr
}

func runPilot(ctx context.Context, client *proxmox.Client, cfg pveConfig, data, mode, approval string) (any, error) {
	lock, err := state.LockController(data)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	operator, err := state.LockOperator(data)
	if err != nil {
		return nil, err
	}
	defer operator.Close()
	if mode != "status" {
		store, err := control.Open(ctx, filepath.Join(data, "control.db"))
		if err != nil {
			return nil, err
		}
		defer store.Close()
		policy, err := store.Read(ctx)
		if err != nil {
			return nil, err
		}
		cleanup := mode == "reconcile" || mode == "stop" || mode == "force-stop" || mode == "delete"
		if (policy.StartsPaused && !cleanup) || policy.ProviderRestoreLock {
			return nil, errors.New("pilot writes blocked by scheduling pause or restore lock")
		}
	}
	db, err := scheduler.OpenStore(ctx, filepath.Join(data, "pilot.db"))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	journal := pool.Clones{DB: db, Now: time.Now}
	// The offline pilot shares the managed controller's journal and limits.
	if mode == "clone" || mode == "start" {
		path := filepath.Join(data, "setup.db")
		if _, err := os.Stat(path); err == nil {
			setup, err := sql.Open("sqlite", path)
			if err != nil {
				return nil, err
			}
			defer setup.Close()
			var raw []byte
			err = setup.QueryRowContext(ctx, "SELECT body FROM managed_config WHERE id=1").Scan(&raw)
			if err == nil {
				managed, err := loadManagedConfig(raw)
				if err != nil {
					return nil, err
				}
				journal.Budgets = managed.ClusterBudgets
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return executePilot(ctx, journal, client, cfg, data, mode, approval, "", 1, 15*time.Minute)
}

func executePilot(ctx context.Context, journal pool.Clones, client *proxmox.Client, cfg pveConfig, data, mode, approval, poolName string, revision int64, timeout time.Duration) (any, error) {
	if mode == "clone" {
		if _, err := journal.Pilot(ctx, cfg.Pilot.InstanceID); err == nil {
			return nil, errors.New("pilot instance already recorded; use -proxmox-status")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		claimed := false
		ref, err := client.Submit(ctx, cfg.Target, cfg.Pilot, approval, func(plan proxmox.Preview) error {
			if cfg.beforeWrite != nil {
				if err := cfg.beforeWrite(); err != nil {
					return err
				}
			}
			body, err := json.Marshal(plan)
			if err != nil {
				return err
			}
			t, p := plan.Target, plan.Pilot
			if poolName == "" {
				poolName = t.Pool
			}
			job := pool.Clone{AutomaticPool: cfg.automaticPool,
				Connection: provider.Connection{ID: plan.Endpoint, ClusterScope: p.ClusterScope},
				PoolID:     poolName, PoolRevision: revision, Deadline: time.Now().Add(timeout),
				Request: provider.CreateRequest{
					RequestID: approval,
					Identity:  provider.Identity{OwnerID: p.Owner, InstanceID: p.InstanceID, Generation: 1},
					Spec:      provider.Spec{Target: provider.InstanceRef{ExternalID: strconv.Itoa(t.VMID), Node: t.Node}, TemplateRevision: plan.Template.Digest, Storage: t.Storage, ResourcePool: t.Pool},
				},
			}
			if err := journal.ClaimPilot(ctx, job, body); err != nil {
				return err
			}
			claimed = true
			return nil
		})
		if !claimed {
			return nil, err
		}
		// A signal just after the POST must not discard an already received UPID.
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err != nil {
			job, readErr := journal.Pilot(saveCtx, cfg.Pilot.InstanceID)
			if readErr != nil {
				return nil, errors.Join(err, readErr)
			}
			if saveErr := journal.FinishPilot(saveCtx, job, "quarantined", ""); saveErr != nil {
				return nil, errors.Join(err, saveErr)
			}
			job.State = "quarantined"
			return job, err
		}
		if err := journal.SavePilotTask(saveCtx, approval, ref); err != nil {
			return nil, errors.Join(provider.ErrUnknown, err)
		}
	}
	return followPilot(ctx, journal, client, cfg, data, mode, approval)
}

func followPilot(ctx context.Context, journal pool.Clones, client *proxmox.Client, cfg pveConfig, data, mode, approval string) (any, error) {
	job, err := journal.Pilot(ctx, cfg.Pilot.InstanceID)
	if err != nil {
		return nil, err
	}
	var plan proxmox.Preview
	if json.Unmarshal(job.Plan, &plan) != nil || plan.Approval() != job.RequestID || job.Generation != 1 || plan.Pilot != cfg.Pilot || plan.Target != cfg.Target ||
		!client.Matches(plan) {
		return nil, errors.New("pilot configuration differs from journal")
	}
	if job.State == "quarantined" {
		return job, provider.ErrConflict
	}
	if job.State != "cloning" && job.State != "unknown" {
		return advancePilot(ctx, journal, client, job, plan, cfg, data, mode, approval)
	}
	if mode != "status" && mode != "clone" {
		return job, provider.ErrConflict
	}
	finish := func(state, uuid string, cause error) (any, error) {
		if err := journal.FinishPilot(ctx, job, state, uuid); err != nil {
			return job, errors.Join(err, cause)
		}
		job.State, job.UUID = state, uuid
		return job, cause
	}
	if job.Task.ID == "" {
		return finish("quarantined", "", errors.New("missing UPID; inspect manually and do not resubmit"))
	}
	// Short bounded polling windows keep the CLI interruptible. The original
	// absolute deadline survives every restart and cannot be extended by polling.
	for attempt := 0; attempt < 6; attempt++ {
		if !journal.Now().Before(job.Deadline) {
			return finish("quarantined", "", errors.New("pilot deadline exceeded"))
		}
		status, err := client.CloneTask(ctx, plan.Target, job.Task)
		if err == nil && status.Done {
			if !status.Success {
				return finish("quarantined", "", errors.New("Proxmox clone task failed"))
			}
			var vm proxmox.Machine
			vm, err = client.VerifyClone(ctx, plan)
			if err == nil {
				job.Volume, job.Digest = vm.Volume, vm.Digest
				return finish("cloned", vm.UUID, nil)
			}
		}
		if errors.Is(err, provider.ErrConflict) {
			return finish("quarantined", "", err)
		}
		if err != nil && !errors.Is(err, provider.ErrUnknown) && !errors.Is(err, provider.ErrTemporary) {
			return finish("unknown", "", err)
		}
		if attempt == 5 {
			if err != nil {
				return finish("unknown", "", err)
			}
			return job, errors.New("task still running; continue with -proxmox-status")
		}
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return job, provider.ErrUnknown
}
