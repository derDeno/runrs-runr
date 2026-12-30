//go:build !linux && !darwin

package host

import (
	"context"
	"errors"
)

func RunAgent(context.Context, string, string, bool) error {
	return errors.New("native host mode requires Linux or macOS")
}

func RunNativeWorker(string, string) error {
	return errors.New("native jobs require macOS")
}
