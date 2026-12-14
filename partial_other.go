//go:build !darwin && !linux

package portus

import (
	"errors"
	"os"
)

func lockPartial(*os.Root, string) (*os.File, error) {
	return nil, errors.New("portus: transfer requires Linux or macOS")
}
