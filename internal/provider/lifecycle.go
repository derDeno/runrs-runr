package provider

import "time"

// Lifecycle holds optional pool limits in seconds. Zero preserves legacy behavior.
type Lifecycle struct {
	Ready, Lifetime                                  int
	Boot, Registration, Pickup, Job, Abort, Disposal int
}

func (l Lifecycle) Valid() bool {
	valid := func(n, low, high int) bool { return n == 0 || n >= low && n <= high }
	return valid(l.Ready, 60, 30*86400) && valid(l.Lifetime, 60, 30*86400) &&
		(l.Lifetime == 0 || l.Ready <= l.Lifetime) && valid(l.Boot, 10, 3600) && valid(l.Registration, 10, 3600) &&
		valid(l.Pickup, 10, 3600) && valid(l.Job, 10, 21600) && valid(l.Abort, 10, 300) && valid(l.Disposal, 10, 3600)
}

func (l Lifecycle) ActionTimeout(action string) time.Duration {
	var seconds int
	switch action {
	case "start":
		seconds = l.Boot
	case "stop", "force-stop", "delete":
		seconds = l.Disposal
	}
	if seconds == 0 {
		return 15 * time.Minute
	}
	return time.Duration(seconds) * time.Second
}

// AdmissionDeadline never extends a deadline on restart or after a change in demand.
// Only a prepared, powered-off reserve counts towards the ready age.
func (l Lifecycle) AdmissionDeadline(state string, created, prepared, started int64) (int64, string) {
	var deadline int64
	var reason string
	add := func(base int64, seconds int, label string) {
		if seconds == 0 {
			return
		}
		at := base + int64(seconds)*1000
		if deadline == 0 || at < deadline {
			deadline, reason = at, label
		}
	}
	add(created, l.Lifetime, "lifetime")
	switch state {
	case "prepared":
		add(prepared, l.Ready, "ready")
	case "running":
		add(started, l.Registration, "registration")
	}
	return deadline, reason
}
