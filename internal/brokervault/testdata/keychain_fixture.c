#include "../vault_darwin.h"
#include <stdio.h>
#include <string.h>

// These constants are public fixtures and have no provider or operator access.
static const char fixturePassword[] = "disposable-factory-keychain-fixture";
static const unsigned char fixtureKey[] = "sk-synthetic-broker-key-abcdefghijklmnopqrstuvwxyz";

static const unsigned char rotatedFixtureKey[] = "sk-rotated-disposable-key-abcdefghijklmnopqrstuvwxyz";

static bool replace_fixture_content(SecKeychainRef keychain, const void *value, UInt32 length) {
    SecKeychainItemRef item = NULL;
    OSStatus status = SecKeychainFindGenericPassword(keychain,
        sizeof(BROKER_KEYCHAIN_SERVICE) - 1, BROKER_KEYCHAIN_SERVICE,
        sizeof(BROKER_KEYCHAIN_ACCOUNT) - 1, BROKER_KEYCHAIN_ACCOUNT,
        NULL, NULL, &item);
    if (status == errSecSuccess) {
        status = SecKeychainItemModifyContent(item, NULL, length, value);
    }
    if (item) CFRelease(item);
    return status == errSecSuccess;
}

static bool fixture_checks_owner_policy(void) {
    SecTrustedApplicationRef trusted = NULL;
    SecAccessRef proposed = NULL;
    CFArrayRef onlyBroker = NULL;
    CFArrayRef ownerEntries = NULL;
    bool success = false;
    // Inspect synthetic policy objects only. No Keychain item is modified.
    if (SecTrustedApplicationCreateFromPath(NULL, &trusted)) goto done;
    const void *apps[] = {trusted};
    onlyBroker = CFArrayCreate(kCFAllocatorDefault, apps, 1, &kCFTypeArrayCallBacks);
    if (!onlyBroker || SecAccessCreate(CFSTR("Synthetic broker policy"), onlyBroker, &proposed) ||
        !broker_keychain_access_matches(proposed, trusted)) goto done;
    ownerEntries = SecAccessCopyMatchingACLList(proposed, kSecACLAuthorizationChangeACL);
    if (!ownerEntries || CFArrayGetCount(ownerEntries) != 1) goto done;
    SecACLRef owner = (SecACLRef)CFArrayGetValueAtIndex(ownerEntries, 0);
    if (SecACLSetContents(owner, onlyBroker, CFSTR("Synthetic owner override"), 0)) goto done;
    success = !broker_keychain_access_matches(proposed, trusted);
done:
    if (ownerEntries) CFRelease(ownerEntries);
    if (proposed) CFRelease(proposed);
    if (onlyBroker) CFRelease(onlyBroker);
    if (trusted) CFRelease(trusted);
    return success;
}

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
    } else if (!strcmp(action, "enroll-rotated")) {
        if (broker_vault_enroll(keychain, rotatedFixtureKey, sizeof(rotatedFixtureKey) - 1) != BROKER_VAULT_OK) exitCode = 16;
    } else if (!strcmp(action, "duplicate")) {
        if (broker_vault_enroll(keychain, fixtureKey, sizeof(fixtureKey) - 1) != BROKER_VAULT_DUPLICATE) exitCode = 7;
    } else if (!strcmp(action, "wrong-policy-item")) {
        if (SecKeychainAddGenericPassword(keychain,
            sizeof(BROKER_KEYCHAIN_SERVICE) - 1, BROKER_KEYCHAIN_SERVICE,
            sizeof(BROKER_KEYCHAIN_ACCOUNT) - 1, BROKER_KEYCHAIN_ACCOUNT,
            sizeof(fixtureKey) - 1, fixtureKey, NULL)) exitCode = 8;
    } else if (!strcmp(action, "oversize-content")) {
        unsigned char oversized[BROKER_KEY_MAX_BYTES + 1];
        memset(oversized, 'x', sizeof(oversized));
        if (!replace_fixture_content(keychain, oversized, sizeof(oversized))) exitCode = 19;
        memset_s(oversized, sizeof(oversized), 0, sizeof(oversized));
    } else if (!strcmp(action, "remove")) {
        if (broker_vault_remove(keychain) != BROKER_VAULT_OK) exitCode = 21;
    } else if (!strcmp(action, "remove-missing")) {
        if (broker_vault_remove(keychain) != BROKER_VAULT_MISSING) exitCode = 22;
    } else if (!strcmp(action, "lock")) {
        if (SecKeychainLock(keychain)) exitCode = 9;
    } else if (!strcmp(action, "unlock")) {
        if (SecKeychainUnlock(keychain, sizeof(fixturePassword) - 1, fixturePassword, true)) exitCode = 10;
    } else if (!strcmp(action, "owner-policy")) {
        if (!fixture_checks_owner_policy()) exitCode = 15;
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
        } else if (!strcmp(action, "use-rotated")) {
            if (status != BROKER_VAULT_OK || length != sizeof(rotatedFixtureKey) - 1 ||
                memcmp(key, rotatedFixtureKey, length)) exitCode = 17;
#ifdef EXPORT_SYNTHETIC_KEY
        } else if (!strcmp(action, "read-synthetic")) {
            // Only pass the known public fixture values to the integration test.
            bool original = length == sizeof(fixtureKey) - 1 && !memcmp(key, fixtureKey, length);
            bool rotated = length == sizeof(rotatedFixtureKey) - 1 && !memcmp(key, rotatedFixtureKey, length);
            if (status != BROKER_VAULT_OK || (!original && !rotated) ||
                fwrite(key, 1, length, stdout) != length) exitCode = 18;
#endif
        } else if (!strcmp(action, "blocked")) {
            if (status != BROKER_VAULT_POLICY || length != 0) exitCode = 12;
        } else if (!strcmp(action, "removed")) {
            if (status != BROKER_VAULT_UNAVAILABLE || length != 0) exitCode = 23;
        } else if (!strcmp(action, "locked")) {
            if (status != BROKER_VAULT_UNAVAILABLE || length != 0) exitCode = 13;
        } else if (!strcmp(action, "invalid-content")) {
            if (status != BROKER_VAULT_INVALID_KEY || length != 0) {
                fprintf(stderr, "fixture malformed content status %d, length %u\n", status, (unsigned)length);
                exitCode = 20;
            }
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
