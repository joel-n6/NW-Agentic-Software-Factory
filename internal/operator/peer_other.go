//go:build !darwin && !linux

package operator

import "errors"

func peerUID(int) (uint32, error) {
	return 0, errors.New("operator peer credentials require macOS or Linux")
}
