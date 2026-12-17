//go:build !darwin || !cgo

package appsign

func sign(Pin, []byte) ([]byte, error) { return nil, ErrUnavailable }
