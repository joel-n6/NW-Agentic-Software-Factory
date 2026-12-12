//go:build darwin && cgo

package brokervault

/*
#include <os/log.h>
#include <stdlib.h>

static void log_provider_failure(const char *message) {
    static os_log_t provider;
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        provider = os_log_create("org.nwagentic.software-factory.credential-broker", "provider");
    });
    os_log_error(provider, "%{public}s", message);
}
*/
import "C"

import "unsafe"

// LogProviderFailure writes one sanitized record to the macOS system log, where
// an administrator can read it. The caller must exclude secrets and content.
func LogProviderFailure(message string) {
	native := C.CString(message)
	defer C.free(unsafe.Pointer(native))
	C.log_provider_failure(native)
}
