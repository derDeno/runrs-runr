package simulation

import (
	"context"
	_ "embed"
	"encoding/json"
	"time"
)

type Job struct {
	InstallationID int64     `json:"installation_id"`
	RepositoryID   int64     `json:"repository_id"`
	JobID          int64     `json:"job_id"`
	Organization   string    `json:"organization"`
	Profile        string    `json:"profile"`
	QueuedAt       time.Time `json:"queued_at"`
}

type Phase string

const (
	Reserved  Phase = "reserved"
	Running   Phase = "running"
	Completed Phase = "completed"
	Cleaned   Phase = "cleaned"
)

type Assignment struct {
	ID    int64 `json:"id"`
	Job   Job   `json:"job"`
	Phase Phase `json:"phase"`
}

// JobSource supplies the initial queue for a controller process.
type JobSource interface {
	Jobs(context.Context) ([]Job, error)
}

type Fixture struct{}

//go:embed testdata/jobs.json
var fixture []byte

func (Fixture) Jobs(context.Context) ([]Job, error) {
	var jobs []Job
	err := json.Unmarshal(fixture, &jobs)
	return jobs, err
}
