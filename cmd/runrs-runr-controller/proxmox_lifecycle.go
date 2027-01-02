package main

import (
	"context"
	"errors"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
)

func pilotTransition(state, action string, resize bool) (string, error) {
	switch action {
	case "configure":
		if state == "cloned" {
			if resize {
				return "configured", nil
			}
			return "prepared", nil
		}
	case "resize":
		if state == "configured" && resize {
			return "prepared", nil
		}
	case "start":
		if state == "prepared" {
			return "running", nil
		}
	case "stop", "force-stop":
		if state == "running" {
			return "stopped", nil
		}
	case "delete":
		switch state {
		case "cloned", "configured", "prepared", "stopped":
			return "deleted", nil
		}
	}
	return "", provider.ErrConflict
}

func advancePilot(ctx context.Context, journal pool.Clones, client *proxmox.Client, job pool.PilotClone, plan proxmox.Preview, cfg pveConfig, data, mode, approval string) (any, error) {
	active, err := journal.PendingPilot(ctx, job, plan.Pilot.Lifecycle)
	if err != nil {
		return nil, err
	}
	job.Operation = active
	if mode == "status" && active == nil {
		return job, nil
	}
	if job.Volume == "" || job.Digest == "" || job.UUID == "" {
		return job, errors.New("pilot has no verified disk or configuration binding")
	}
	if mode != "status" && (approval != job.RequestID || active != nil) {
		return job, errors.New("pilot approval mismatch or open operation; check -proxmox-status")
	}
	pinned := proxmox.Machine{UUID: job.UUID, Volume: job.Volume, Digest: job.Digest}
	if mode == "run" || mode == "reconcile" {
		if mode == "run" && job.State != "running" || mode == "reconcile" && job.State != "stopped" {
			return job, provider.ErrConflict
		}
		err := runNativePilot(ctx, journal, client, plan, pinned, job, cfg, data, mode)
		latest, readErr := journal.Pilot(ctx, job.InstanceID)
		return latest, errors.Join(err, readErr)
	}
	if mode == "delete" {
		var held bool
		if err := journal.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reservations WHERE host=? AND phase!='closed')", "vm:"+job.InstanceID).Scan(&held); err != nil {
			return job, err
		}
		if held {
			return job, errors.New("reconcile the stopped guest registration before deletion")
		}
	}
	if mode == "identify" {
		if job.State != "running" {
			return job, provider.ErrConflict
		}
		return identifyPilot(ctx, client, plan, pinned, job, cfg.Bootstrap, data)
	}
	action := mode
	if active != nil {
		action = active.Action
	}
	next, err := pilotTransition(job.State, action, plan.ResizePending)
	if err != nil {
		return job, err
	}
	if active == nil {
		var request string
		ref, sendErr := client.Mutate(ctx, plan, pinned, action, func() error {
			if cfg.beforeWrite != nil {
				if err := cfg.beforeWrite(); err != nil {
					return err
				}
			}
			if action == "stop" || action == "force-stop" || action == "delete" {
				if err := revokePilot(ctx, data, job); err != nil {
					return err
				}
			}
			var claimErr error
			request, claimErr = journal.BeginPilotAction(ctx, job, action, plan.Pilot.Lifecycle)
			return claimErr
		})
		if request == "" {
			return job, sendErr
		}
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if ref.ID != "" {
			if err := journal.SavePilotTask(saveCtx, request, ref); err != nil {
				return job, errors.Join(provider.ErrUnknown, err)
			}
		}
		active, err = journal.PendingPilot(saveCtx, job, plan.Pilot.Lifecycle)
		if err != nil || active == nil {
			return job, errors.Join(provider.ErrUnknown, err)
		}
		job.Operation = active
		if sendErr != nil && !errors.Is(sendErr, provider.ErrUnknown) {
			if err := journal.CompletePilotAction(saveCtx, job, *active, "quarantined", job.Digest, "quarantined"); err != nil {
				return job, err
			}
			job.State = "quarantined"
			return job, sendErr
		}
	}
	finish := func(state, digest, result string, cause error) (any, error) {
		if err := journal.CompletePilotAction(ctx, job, *active, state, digest, result); err != nil {
			return job, errors.Join(err, cause)
		}
		job.State, job.Digest = state, digest
		return job, cause
	}
	quarantine := func(err error) (any, error) { return finish("quarantined", job.Digest, "quarantined", err) }
	// Synchronous configuration and absolute resize can be verified by reading
	// back the requested values even when the response was lost.
	if active.Task.ID == "" && action != "configure" && action != "resize" {
		return quarantine(errors.New("missing Proxmox task ID; manual inspection required"))
	}
	for attempt := 0; attempt < 6; attempt++ {
		if !journal.Now().Before(active.Deadline) {
			return quarantine(errors.New("pilot action deadline exceeded"))
		}
		if active.Task.ID != "" {
			status, err := client.ActionTask(ctx, plan.Target, action, active.Task)
			if errors.Is(err, provider.ErrConflict) {
				return quarantine(err)
			}
			if err != nil {
				return job, err
			}
			if !status.Done {
				if attempt == 5 {
					return job, errors.New("task still running; continue with -proxmox-status")
				}
				select {
				case <-ctx.Done():
					return job, ctx.Err()
				case <-time.After(2 * time.Second):
					continue
				}
			}
			if !status.Success {
				if action == "stop" {
					// Only an explicitly requested hard stop may follow a failed shutdown.
					if _, err := client.VerifyAction(ctx, plan, pinned, "start"); err == nil {
						return finish("running", job.Digest, "failed", errors.New("shutdown failed; VM still running"))
					}
				}
				return quarantine(errors.New("Proxmox task failed"))
			}
		}
		vm, err := client.VerifyAction(ctx, plan, pinned, action)
		if errors.Is(err, provider.ErrConflict) {
			return quarantine(err)
		}
		if err != nil {
			return job, err
		}
		return finish(next, vm.Digest, "verified", nil)
	}
	return job, provider.ErrUnknown
}
