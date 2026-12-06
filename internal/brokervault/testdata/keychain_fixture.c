#include "../vault_darwin.h"
#include <stdio.h>
#include <string.h>

// These constants are public fixtures and have no provider or operator access.
static const char fixturePassword[] = "disposable-factory-keychain-fixture";
static const unsigned char fixtureKey[] = "sk-synthetic-broker-key-abcdefghijklmnopqrstuvwxyz";

int main(int argc, char **argv) {
    if (argc != 3) return 1;
    SecKeychainRef keychain = NULL;
    const char *action = argv[1];
    const char *path = argv[2];
    if (SecKeychainSetUserInteractionAllowed(false)) return 2;
    if (!strcmp(action, "create")) {
        if (SecKeychainCreate(path, sizeof(fixturePassword) - 1, fixturePassword, false, NULL, &keychain)) return 3;
    } else if (SecKeychainOpen(path, &keychain)) {
        return 4;
    }
    int exitCode = 0;
    if (!strcmp(action, "delete")) {
        if (SecKeychainDelete(keychain)) exitCode = 5;
    } else if (!strcmp(action, "enroll")) {
        if (broker_vault_enroll(keychain, fixtureKey, sizeof(fixtureKey) - 1) != BROKER_VAULT_OK) exitCode = 6;
    } else if (!strcmp(action, "duplicate")) {
        if (broker_vault_enroll(keychain, fixtureKey, sizeof(fixtureKey) - 1) != BROKER_VAULT_DUPLICATE) exitCode = 7;
    } else if (!strcmp(action, "wrong-policy-item")) {
        if (SecKeychainAddGenericPassword(keychain,
            sizeof(BROKER_KEYCHAIN_SERVICE) - 1, BROKER_KEYCHAIN_SERVICE,
            sizeof(BROKER_KEYCHAIN_ACCOUNT) - 1, BROKER_KEYCHAIN_ACCOUNT,
            sizeof(fixtureKey) - 1, fixtureKey, NULL)) exitCode = 8;
    } else if (!strcmp(action, "lock")) {
        if (SecKeychainLock(keychain)) exitCode = 9;
    } else if (!strcmp(action, "unlock")) {
        if (SecKeychainUnlock(keychain, sizeof(fixturePassword) - 1, fixturePassword, true)) exitCode = 10;
    } else if (strcmp(action, "create")) {
        unsigned char key[BROKER_KEY_MAX_BYTES] = {0};
        UInt32 length = 0;
        int status = broker_vault_read(keychain, key, &length);
        if (!strcmp(action, "use")) {
            if (status != BROKER_VAULT_OK || length != sizeof(fixtureKey) - 1 ||
                memcmp(key, fixtureKey, length)) {
                fprintf(stderr, "fixture broker use failed with status %d\n", status);
                exitCode = 11;
            }
        } else if (!strcmp(action, "blocked")) {
            if (status != BROKER_VAULT_POLICY || length != 0) exitCode = 12;
        } else if (!strcmp(action, "locked")) {
            if (status != BROKER_VAULT_UNAVAILABLE || length != 0) exitCode = 13;
        } else {
            exitCode = 14;
        }
        memset_s(key, sizeof(key), 0, sizeof(key));
    }
    CFRelease(keychain);
    return exitCode;
}

#ifdef SECOND_FIXTURE
const char *FixtureExecutableIdentity(void) { return "different compiled fixture"; }
#endif
