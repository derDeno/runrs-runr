package host

import (
	"encoding/hex"
	"errors"
	"regexp"
	"time"
)

var (
	releaseTag = regexp.MustCompile("^v[0-9]+[.][0-9]+[.][0-9]+$")
	devTag     = regexp.MustCompile("^runrs-runr-[0-9]+[.][0-9]+[.][0-9]+-dev-g[0-9a-f]{12}$")
)

// AgentArchive is shared by the controller's release lookup and the agent's
// downloader. The update command cannot supply a URL or local file name.
func AgentArchive(tag, platform string) string {
	channel := "latest"
	if devTag.MatchString(tag) {
		channel = "dev"
	} else if !releaseTag.MatchString(tag) {
		return ""
	}
	return "runrs-runr-agent-" + platform + "-" + channel + ".tar.gz"
}

type pendingUpdate struct {
	command    AgentUpdate
	generation int64
	platform   string
	deadline   time.Time
	delivered  bool
	result     string
}

const UpdatePending = "Updating agent"

func (c *Controller) UpdateStatus(item HostRecord) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.updateStatus(item)
}

func (c *Controller) updateStatus(item HostRecord) string {
	request := c.updates[item.Name]
	if request == nil || request.generation != item.Generation || item.Enrollment != "enrolled" {
		return ""
	}
	if request.result != "" {
		return request.result
	}
	if !c.now().Before(request.deadline) {
		return "Agent update unconfirmed. Check the agent log."
	}
	return UpdatePending
}

func (c *Controller) QueueUpdate(item HostRecord, update AgentUpdate) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !item.hasReport() || item.Poll.UpdatePlatform() == "" || !item.Poll.Idle() ||
		len(c.commands[item.Name]) != 0 || c.updateStatus(item) == UpdatePending {
		return errors.New("host is not ready for an agent update")
	}
	update.ID = hex.EncodeToString(randBytes()[:16])
	c.updates[item.Name] = &pendingUpdate{
		command: update, generation: item.Generation, platform: item.Poll.UpdatePlatform(),
		deadline: c.now().Add(time.Minute),
	}
	return nil
}

// Deliver once to the same enrollment, on a fresh idle poll without any
// runner command. A lost response must never cause repeated restarts.
func (c *Controller) pollUpdate(name string, generation int64, report Poll) *AgentUpdate {
	request := c.updates[name]
	if request == nil || generation != request.generation || report.UpdatePlatform() != request.platform {
		return nil
	}
	if request.delivered {
		if result := report.Inventory.Update; result.ID == request.command.ID {
			request.result = "Agent updated"
			if result.Failed {
				request.result = "Agent update failed. Check the agent log."
			}
		}
		return nil
	}
	if !c.now().Before(request.deadline) || !report.Idle() {
		return nil
	}
	request.delivered = true
	request.deadline = c.now().Add(5 * time.Minute)
	return &request.command
}
