package provider

import (
	"testing"
	"time"
)

func TestLifecycleDeadlines(t *testing.T) {
	l := Lifecycle{Ready: 60, Lifetime: 300, Registration: 30, Boot: 45, Disposal: 90}
	if !l.Valid() {
		t.Fatal("valid lifecycle rejected")
	}
	for _, bad := range []Lifecycle{{Ready: 59}, {Ready: 90, Lifetime: 60}, {Lifetime: 2592001}, {Boot: -1}, {Pickup: 3601}, {Job: 21601}, {Registration: 5}, {Abort: 301}, {Disposal: 9}} {
		if bad.Valid() {
			t.Fatal("accepted", bad)
		}
	}
	for _, tc := range []struct {
		state             string
		started, deadline int64
		reason            string
	}{
		{"prepared", 0, 81000, "ready"}, {"running", 85000, 115000, "registration"}, {"running", 290000, 301000, "lifetime"}, {"configured", 0, 301000, "lifetime"},
	} {
		if at, why := l.AdmissionDeadline(tc.state, 1000, 21000, tc.started); at != tc.deadline || why != tc.reason {
			t.Fatal(tc, at, why)
		}
	}
	if at, _ := (Lifecycle{}).AdmissionDeadline("prepared", 1, 2, 0); at != 0 {
		t.Fatal("legacy VM expired")
	}
	for action, seconds := range map[string]int{"start": 45, "stop": 90, "delete": 90, "force-stop": 90, "configure": 900, "resize": 900} {
		if l.ActionTimeout(action) != time.Duration(seconds)*time.Second {
			t.Fatal(action)
		}
	}
}
