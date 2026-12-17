package appsign

import (
	"encoding/base64"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestSignerRequiresAppPinAndBoundedLifetime(t *testing.T) {
	p := Pin{AppID: 123, PublicSHA256: contracts.SHA256([]byte("test"))}
	now := time.Unix(1000, 0)
	calls := 0
	fn := func(pin Pin, msg []byte) ([]byte, error) {
		calls++
		if pin != p {
			t.Fatal("wrong pin")
		}
		parts := strings.Split(string(msg), ".")
		decode := func(s string) string {
			b, err := base64.RawURLEncoding.DecodeString(s)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		if len(parts) != 2 || decode(parts[0]) != "{\"alg\":\"RS256\",\"typ\":\"JWT\"}" || decode(parts[1]) != "{\"iss\":\"123\",\"iat\":940,\"exp\":1300}" {
			t.Fatal("unexpected claims")
		}
		return make([]byte, 256), nil
	}
	if _, err := p.reader(456, now, fn); err == nil || calls != 0 {
		t.Fatal("wrong App")
	}
	r, err := p.reader(123, now, fn)
	if err != nil || calls != 1 {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil || strings.Count(string(b), ".") != 2 {
		t.Fatal("invalid compact form")
	}
	if _, err = p.reader(123, now, func(Pin, []byte) ([]byte, error) { return nil, ErrUnavailable }); err == nil {
		t.Fatal("signing fallback")
	}
}

func TestReadinessSignsOnlyFixedChallenge(t *testing.T) {
	p := Pin{AppID: 123, PublicSHA256: contracts.SHA256([]byte("public"))}
	calls := 0
	var buf []byte
	sign := func(got Pin, b []byte) ([]byte, error) {
		calls++
		if got != p || string(b) != "nwaf-app-readiness-v1:123" {
			t.Fatal("unexpected signing request")
		}
		buf = []byte(strings.Repeat("a", 256))
		return buf, nil
	}
	if p.check(124, sign) == nil || calls != 0 {
		t.Fatal("wrong App reached signer")
	}
	if err := p.check(123, sign); err != nil || calls != 1 {
		t.Fatal(err)
	}
	for _, b := range buf {
		if b != 0 {
			t.Fatal("signature retained")
		}
	}
	for _, n := range []int{0, 255, 513} {
		if p.check(123, func(Pin, []byte) ([]byte, error) { return make([]byte, n), nil }) == nil {
			t.Fatalf("accepted %d bytes", n)
		}
	}
	if p.check(123, func(Pin, []byte) ([]byte, error) { return make([]byte, 256), ErrUnavailable }) == nil {
		t.Fatal("ignored signer error")
	}
}
