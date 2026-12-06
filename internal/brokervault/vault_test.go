package brokervault

import (
	"strings"
	"testing"
)

func TestValidateOpenAIKeys(t *testing.T) {
	for _, test := range []struct {
		key   string
		valid bool
	}{
		{"sk-" + strings.Repeat("A", 13), true},
		{"sk-" + strings.Repeat("A", 497), true},
		{"sk-proj-Example_Public_123456", true},
		{"sk-" + strings.Repeat("A", 498), false},
		{"sk-short", false},
		{"operator-password", false},
		{"sk-Example_With_Newline\n", false},
	} {
		if validKey([]byte(test.key)) != test.valid {
			t.Errorf("unexpected validation for input of length %d", len(test.key))
		}
	}
}
