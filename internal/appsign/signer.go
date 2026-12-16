// Package appsign signs short-lived GitHub App requests through a platform
// identity. Neither the key nor a bearer is an argument, file, or log field.
package appsign

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

var ErrUnavailable = errors.New("noninteractive App signing unavailable")

// Pin identifies one enrolled RSA key by the digest of its public PKCS#1 DER.
type Pin struct {
	AppID        uint64 `json:"app_id,string"`
	PublicSHA256 string `json:"public_sha256"`
}

type nativeSign func(Pin, []byte) ([]byte, error)

func (p Pin) Reader(expected uint64) (io.Reader, error) {
	return p.reader(expected, time.Now(), sign)
}

func (p Pin) reader(expected uint64, now time.Time, fn nativeSign) (io.Reader, error) {
	if expected == 0 || p.AppID != expected || !contracts.IsDigest(p.PublicSHA256) || now.IsZero() {
		return nil, ErrUnavailable
	}
	enc := base64.RawURLEncoding.EncodeToString
	header := enc([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload := enc([]byte(fmt.Sprintf(`{"iss":"%d","iat":%d,"exp":%d}`, expected, now.Unix()-60, now.Unix()+300)))
	message := []byte(header + "." + payload)
	signature, err := fn(p, message)
	if err != nil || len(signature) < 256 || len(signature) > 512 {
		return nil, ErrUnavailable
	}
	return bytes.NewReader(append(append(message, '.'), enc(signature)...)), nil
}
