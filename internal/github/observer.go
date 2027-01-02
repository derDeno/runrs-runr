package github

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/sqlite"
)

type Observer struct {
	settings       Settings
	store          jobStore
	log            *slog.Logger
	wake           chan struct{}
	assignmentView func(context.Context) ([]AssignmentView, error)
	placementView  func(context.Context) (map[JobKey]Placement, error)
	operator       *control.Store
}

func (o *Observer) SetOperator(store *control.Store) { o.operator = store }

func (o *Observer) SetAssignmentView(view func(context.Context) ([]AssignmentView, error)) {
	o.assignmentView = view
}

func (o *Observer) SetPlacementView(view func(context.Context) (map[JobKey]Placement, error)) {
	o.placementView = view
}

func Open(ctx context.Context, path string, settings Settings, logger *slog.Logger) (*Observer, error) {
	db, err := sqlite.Open(ctx, path, schema, pilotSchema, jobTimeSchema)
	if err != nil {
		return nil, err
	}
	return &Observer{settings: settings, store: jobStore{db: db}, log: logger, wake: make(chan struct{}, 1)}, nil
}

func (o *Observer) Close() error {
	return o.store.db.Close()
}

func (o *Observer) Background(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()
	for _, app := range o.settings.Apps {
		for _, installation := range app.Installations {
			client := newAPI(app, installation, false)
			workers.Go(func() { o.syncLoop(ctx, client) })
		}
	}
	o.processDeliveries(ctx)
}

func (o *Observer) processDeliveries(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		for {
			more, err := o.store.processNext(ctx, o.settings)
			if err != nil && ctx.Err() == nil {
				o.log.Error("process GitHub webhook", "error", err)
			}
			if err != nil || !more {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-o.wake:
		case <-ticker.C:
		}
	}
}

func (s Settings) authorize(app string, installationID, repositoryID int64) (Repository, bool) {
	for _, candidate := range s.Apps {
		if candidate.Name != app {
			continue
		}
		for _, installation := range candidate.Installations {
			if installation.ID != installationID {
				continue
			}
			for _, repo := range installation.Repositories {
				if repo.ID == repositoryID {
					return repo, true
				}
			}
		}
	}
	return Repository{}, false
}

func (s Settings) organizationMatches(app string, id int64, organization string) bool {
	for _, candidate := range s.Apps {
		if candidate.Name != app {
			continue
		}
		for _, installation := range candidate.Installations {
			if installation.ID == id {
				return strings.EqualFold(installation.Organization, organization)
			}
		}
	}
	return false
}
