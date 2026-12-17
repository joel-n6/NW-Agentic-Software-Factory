//go:build darwin && cgo

// Reuse the broker's signed-application ACL and noninteractive System
// Keychain implementation in a different executable and item namespace.
#define FACTORY_ACCEPTANCE_SERVICE
#include "../../internal/brokervault/vault_darwin.c"
