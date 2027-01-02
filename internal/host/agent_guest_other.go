//go:build !linux

package host

import (
	"context"
	"errors"
)

func RunNativeGuestWithTrust(context.Context, string, string, GuestTrust) error {
	return errors.New("native guest requires Linux")
}
