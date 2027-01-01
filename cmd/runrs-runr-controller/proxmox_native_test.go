package main

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/host"
)

func TestNativePrivilegeWait(t *testing.T) {
	for _, scenario := range []string{"removed", "expired", "unexpected assignment"} {
		t.Run(scenario, func(t *testing.T) {
			controller, guest := net.Pipe()
			defer controller.Close()
			defer guest.Close()
			expiry := time.Now().Add(time.Minute)
			if scenario == "expired" {
				expiry = time.Now().Add(-time.Minute)
			}
			result := make(chan error, 1)
			checks := 0
			go func() {
				result <- waitGuestLock(t.Context(), host.NewGuestStream(controller), expiry, func(context.Context) (bool, error) {
					checks++
					return checks == 2, nil
				})
			}()
			stream := host.NewGuestStream(guest)
			report := host.GuestReport{}
			if scenario == "unexpected assignment" {
				report.ID = "rr-bad"
			}
			for range 2 {
				if err := stream.Send(report); err != nil {
					t.Fatal(err)
				}
				if scenario != "removed" {
					break
				}
				var reply host.GuestReply
				if err := stream.Receive(&reply, time.Second); err != nil || reply.Assignment != nil || reply.Finished {
					t.Fatal("unexpected response while awaiting rights change", err)
				}
			}
			if err := <-result; (err == nil) != (scenario == "removed") {
				t.Fatal("wrong permission decision", err)
			}
			if scenario == "removed" && checks != 2 {
				t.Fatal("permission check skipped")
			}
		})
	}
}
