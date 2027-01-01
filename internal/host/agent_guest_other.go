//go:build !linux

package host

import (
	"context"
	"errors"
)

func RunNativeGuest(context.Context, string, string) error {
	return errors.New("native guest requires Linux")
}
