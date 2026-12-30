package github

import "testing"

func TestRunnerOverviewMatchesLiveJobsAndOrdersQueue(t *testing.T) {
	d := dashboard{
		Assignments: []AssignmentView{
			{ID: "rr-a", InstallationID: 1, RunnerID: 7, Host: "lab", Profile: "general"},
			{ID: "rr-b", InstallationID: 1, RunnerID: 8, Host: "lab", Profile: "general", JobID: 5, RepositoryID: 10},
			{ID: "rr-old", InstallationID: 1, Phase: "closed"},
		},
		Jobs: []dashboardJob{
			{ID: 1, State: inProgress, InstallationID: 2, RunnerID: 7},
			{ID: 2, State: queued, queuedAt: 50},
			{ID: 3, State: inProgress, InstallationID: 1, RunnerID: 7, Repository: "app"},
			{ID: 4, State: queued, queuedAt: 20},
			{ID: 5, State: completed, InstallationID: 1, RunnerID: 8, RepositoryID: 10},
		},
	}
	filtered := d
	filtered.Host, filtered.Repository = "lab", "app"
	filtered.filter()
	if len(filtered.Jobs) != 1 || len(filtered.Assignments) != 1 || filtered.Assignments[0].ID != "rr-a" {
		t.Fatal("runner filter missed the live job before the scheduler recorded it")
	}
	d.runnerOverview()
	if len(d.Assignments) != 2 || d.Assignments[0].CurrentJob == nil || d.Assignments[0].CurrentJob.ID != 3 ||
		d.Assignments[1].CurrentJob != nil {
		t.Fatalf("unexpected runner jobs: %+v", d.Assignments)
	}
	if len(d.Jobs) != 2 || d.Jobs[0].ID != 4 || d.Jobs[1].ID != 2 {
		t.Fatalf("unexpected waiting jobs: %+v", d.Jobs)
	}
}
