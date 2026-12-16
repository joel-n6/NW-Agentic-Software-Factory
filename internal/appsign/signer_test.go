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
