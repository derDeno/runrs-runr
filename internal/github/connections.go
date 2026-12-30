package github

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/derDeno/runrs-runr/internal/control"
)

type Connection struct {
	App string
	Installation
}

func (o *Observer) Connections() []Connection {
	var connections []Connection
	for _, app := range o.settings.Apps {
		for _, installation := range app.Installations {
			connections = append(connections, Connection{app.Name, installation})
		}
	}
	return connections
}

func (o *Observer) TestConnection(ctx context.Context, id int64) error {
	policy, err := o.operator.Read(ctx)
	if err != nil {
		return err
	}
	if policy.Installation(id) == control.Disconnected {
		return errors.New("This organization is disconnected from the GitHub App")
	}
	for _, app := range o.settings.Apps {
		for _, installation := range app.Installations {
			if installation.ID != id {
				continue
			}
			client := newAPI(app, installation, false)
			for _, repo := range installation.Repositories {
				endpoint := fmt.Sprintf("%s/repos/%s/%s", client.base, installation.Organization, repo.Name)
				var remote struct {
					ID       int64
					FullName string `json:"full_name"`
				}
				if _, err := client.get(ctx, endpoint, &remote); err != nil {
					return fmt.Errorf("%s: %w", repo.Name, err)
				}
				if remote.ID != repo.ID || !strings.EqualFold(remote.FullName, installation.Organization+"/"+repo.Name) {
					return fmt.Errorf("%s: repository identity differs from the configuration", repo.Name)
				}
				var sample struct {
					Total int `json:"total_count"`
				}
				if _, err := client.get(ctx, endpoint+"/actions/runs?per_page=1", &sample); err != nil {
					return fmt.Errorf("%s Actions read: %w", repo.Name, err)
				}
			}
			return nil
		}
	}
	return errors.New("No GitHub App connection is configured for this organization.")
}
