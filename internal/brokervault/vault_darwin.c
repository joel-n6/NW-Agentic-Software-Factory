//go:build darwin && cgo

#include "vault_darwin.h"
#include <errno.h>
#include <string.h>
#include <sys/acl.h>
#include <sys/stat.h>

bool broker_filesystem_acl_safe(const char *path, bool allowDeny) {
    struct stat info;
    if (lstat(path, &info) || S_ISLNK(info.st_mode)) return false;
    acl_t acl = acl_get_link_np(path, ACL_TYPE_EXTENDED);
    // On macOS ENOENT also means the verified object has no extended ACL.
    if (!acl) {
        if (errno != ENOENT) return false;
        struct stat verified;
        return !lstat(path, &verified) && info.st_dev == verified.st_dev &&
               info.st_ino == verified.st_ino && !S_ISLNK(verified.st_mode);
    }
    bool safe = false;
    int index = ACL_FIRST_ENTRY;
    acl_entry_t entry;
    while (acl_get_entry(acl, index, &entry) == 0) {
        acl_tag_t tag;
        if (!allowDeny || acl_get_tag_type(entry, &tag) || tag != ACL_EXTENDED_DENY) goto done;
        index = ACL_NEXT_ENTRY;
    }
    // Darwin reports EINVAL at the end of its bounded ACL entry sequence.
    safe = errno == EINVAL;
done:
    acl_free(acl);
    return safe;
}

bool broker_private_file_acl_safe(int fd) {
    struct stat info;
    if (fstat(fd, &info) || !S_ISREG(info.st_mode)) return false;
    acl_t acl = acl_get_fd_np(fd, ACL_TYPE_EXTENDED);
    // ENOENT denotes an absent extended ACL on an open macOS inode.
    if (!acl) return errno == ENOENT;
    acl_free(acl);
    return false;
}

// The installed broker has one hardened executable. Keychain binds the ACL
// to its designated requirement, including the code hash for a local build.
static int trusted_broker(SecTrustedApplicationRef *trusted) {
    SecCodeRef running = NULL;
    SecStaticCodeRef executable = NULL;
    CFDictionaryRef signing = NULL;
    CFURLRef executableURL = NULL;
    int result = BROKER_VAULT_SIGNATURE;
    if (SecCodeCopySelf(kSecCSDefaultFlags, &running) ||
        SecCodeCheckValidity(running, kSecCSDefaultFlags, NULL) ||
        SecCodeCopyStaticCode(running, kSecCSDefaultFlags, &executable) ||
        SecCodeCopySigningInformation(executable, kSecCSSigningInformation, &signing)) {
        goto done;
    }
    CFTypeRef identifier = CFDictionaryGetValue(signing, kSecCodeInfoIdentifier);
    CFNumberRef flags = CFDictionaryGetValue(signing, kSecCodeInfoFlags);
    CFDictionaryRef entitlements = CFDictionaryGetValue(signing, kSecCodeInfoEntitlementsDict);
    int options = 0;
    if (!identifier || !CFEqual(identifier, CFSTR(BROKER_KEYCHAIN_SERVICE)) ||
        !flags || !CFNumberGetValue(flags, kCFNumberIntType, &options) ||
        !(options & kSecCodeSignatureRuntime) ||
        (entitlements && CFDictionaryGetCount(entitlements) != 0)) {
        goto done;
    }
    UInt8 path[4096];
    if (SecCodeCopyPath(executable, kSecCSDefaultFlags, &executableURL) ||
        !CFURLGetFileSystemRepresentation(executableURL, true, path, sizeof(path)) ||
        SecTrustedApplicationCreateFromPath((const char *)path, trusted)) {
        goto done;
    }
    result = BROKER_VAULT_OK;
done:
    if (executableURL) CFRelease(executableURL);
    if (signing) CFRelease(signing);
    if (executable) CFRelease(executable);
    if (running) CFRelease(running);
    return result;
}

static int acl_matches(SecACLRef acl, CFDataRef expected) {
    CFArrayRef applications = NULL;
    CFStringRef description = NULL;
    CFDataRef identity = NULL;
    SecKeychainPromptSelector prompt;
    int matches = -1;
    if (SecACLCopyContents(acl, &applications, &description, &prompt)) goto done;
    if (!applications || CFArrayGetCount(applications) != 1) { matches = 0; goto done; }
    if (SecTrustedApplicationCopyData((SecTrustedApplicationRef)CFArrayGetValueAtIndex(applications, 0), &identity)) goto done;
    if (!identity) goto done;
    matches = CFEqual(identity, expected) ? 1 : 0;
done:
    if (identity) CFRelease(identity);
    if (description) CFRelease(description);
    if (applications) CFRelease(applications);
    return matches;
}

static int acl_requires_confirmation(SecACLRef acl) {
    CFArrayRef applications = NULL;
    CFStringRef description = NULL;
    SecKeychainPromptSelector prompt;
    // An absent list trusts every application. An empty list requires
    // interactive owner confirmation, even with the Keychain unlocked.
    int protected = -1;
    if (!SecACLCopyContents(acl, &applications, &description, &prompt)) {
        protected = applications && CFArrayGetCount(applications) == 0 ? 1 : 0;
    }
    if (description) CFRelease(description);
    if (applications) CFRelease(applications);
    return protected;
}

static int broker_keychain_access_status(SecAccessRef access, SecTrustedApplicationRef trusted) {
    CFArrayRef entries = NULL;
    CFDataRef expected = NULL;
    int matches = -1;
    bool read = false, owner = false;
    if (SecAccessCopyACLList(access, &entries) || SecTrustedApplicationCopyData(trusted, &expected) ||
        !entries || !expected) {
        goto done;
    }
    matches = 0;
    for (CFIndex index = 0; index < CFArrayGetCount(entries); index++) {
        SecACLRef entry = (SecACLRef)CFArrayGetValueAtIndex(entries, index);
        CFArrayRef tags = SecACLCopyAuthorizations(entry);
        if (!tags) { matches = -1; goto done; }
        CFRange all = CFRangeMake(0, CFArrayGetCount(tags));
        bool canRead = CFArrayContainsValue(tags, all, kSecACLAuthorizationDecrypt) ||
                       CFArrayContainsValue(tags, all, kSecACLAuthorizationExportClear) ||
                       CFArrayContainsValue(tags, all, kSecACLAuthorizationExportWrapped) ||
                       CFArrayContainsValue(tags, all, kSecACLAuthorizationKeychainItemRead);
        bool changeACL = CFArrayContainsValue(tags, all, kSecACLAuthorizationChangeACL);
        bool changeOwner = CFArrayContainsValue(tags, all, kSecACLAuthorizationChangeOwner);
        bool wildcard = CFArrayContainsValue(tags, all, kSecACLAuthorizationAny);
        bool decrypt = CFArrayContainsValue(tags, all, kSecACLAuthorizationDecrypt);
        CFIndex count = CFArrayGetCount(tags);
        CFRelease(tags);
        if (wildcard || changeOwner) goto done;
        if (changeACL) {
            int confirmation = acl_requires_confirmation(entry);
            if (confirmation < 0) { matches = -1; goto done; }
            if (owner || count != 1 || !confirmation) goto done;
            owner = true;
        }
        if (canRead) {
            int match = acl_matches(entry, expected);
            if (match < 0) { matches = -1; goto done; }
            if (!match) goto done;
        }
        read |= decrypt;
    }
    matches = read && owner ? 1 : 0;
done:
    if (expected) CFRelease(expected);
    if (entries) CFRelease(entries);
    return matches;
}

bool broker_keychain_access_matches(SecAccessRef access, SecTrustedApplicationRef trusted) {
    return broker_keychain_access_status(access, trusted) == 1;
}

// Restrict lookup to one Keychain rather than the account's search list.
static int open_vault(SecKeychainRef *keychain, SecTrustedApplicationRef *trusted, bool requireUnlockStatus) {
    if (*keychain) CFRetain(*keychain);
    if (SecKeychainSetUserInteractionAllowed(false)) return BROKER_VAULT_UNAVAILABLE;
    int result = trusted_broker(trusted);
    if (result != BROKER_VAULT_OK) return result;
    if (!*keychain && SecKeychainCopyDefault(keychain)) {
        return BROKER_VAULT_UNAVAILABLE;
    }
    SecKeychainStatus status = 0;
    if (requireUnlockStatus &&
        (SecKeychainGetStatus(*keychain, &status) || !(status & kSecUnlockStateStatus))) {
        return BROKER_VAULT_UNAVAILABLE;
    }
    return BROKER_VAULT_OK;
}

static int read_vault(SecKeychainRef keychain, unsigned char *key, UInt32 *length, bool requireUnlockStatus) {
    SecKeychainRef selected = keychain;
    SecTrustedApplicationRef trusted = NULL;
    SecKeychainItemRef item = NULL;
    SecAccessRef access = NULL;
    void *data = NULL;
    UInt32 size = 0;
    int result = open_vault(&selected, &trusted, requireUnlockStatus);
    if (result != BROKER_VAULT_OK) goto done;
    if (SecKeychainFindGenericPassword(selected,
            sizeof(BROKER_KEYCHAIN_SERVICE) - 1, BROKER_KEYCHAIN_SERVICE,
            sizeof(BROKER_KEYCHAIN_ACCOUNT) - 1, BROKER_KEYCHAIN_ACCOUNT, NULL, NULL, &item)) {
        result = BROKER_VAULT_UNAVAILABLE;
        goto done;
    }
    if (SecKeychainItemCopyAccess(item, &access)) {
        result = BROKER_VAULT_UNAVAILABLE;
        goto done;
    }
    int policy = broker_keychain_access_status(access, trusted);
    if (policy != 1) {
        result = policy == 0 ? BROKER_VAULT_POLICY : BROKER_VAULT_UNAVAILABLE;
        goto done;
    }
    if (SecKeychainItemCopyContent(item, NULL, NULL, &size, &data)) {
        result = BROKER_VAULT_UNAVAILABLE;
        goto done;
    }
    if (size == 0 || size > BROKER_KEY_MAX_BYTES) {
        result = BROKER_VAULT_INVALID_KEY;
        goto done;
    }
    if (!data) {
        result = BROKER_VAULT_UNAVAILABLE;
        goto done;
    }
    memcpy(key, data, size);
    *length = size;
done:
    if (data) {
        memset_s(data, size, 0, size);
        SecKeychainItemFreeContent(NULL, data);
    }
    if (item) CFRelease(item);
    if (access) CFRelease(access);
    if (trusted) CFRelease(trusted);
    if (selected) CFRelease(selected);
    return result;
}

int broker_vault_read(SecKeychainRef keychain, unsigned char *key, UInt32 *length) {
    return read_vault(keychain, key, length, true);
}

static SecKeychainRef open_system_keychain(void) {
    SecKeychainRef keychain = NULL;
    if (SecKeychainSetUserInteractionAllowed(false) ||
        SecKeychainOpen("/Library/Keychains/System.keychain", &keychain)) {
        if (keychain) CFRelease(keychain);
        return NULL;
    }
    return keychain;
}

int broker_vault_read_system(unsigned char *key, UInt32 *length) {
    SecKeychainRef system = open_system_keychain();
    if (!system) return BROKER_VAULT_UNAVAILABLE;
    // Use the item's actual ACL and non-interactive read as the readiness
    // check. The system store's unlocked status is not a reliable signal
    // from the dedicated daemon account.
    int result = read_vault(system, key, length, false);
    CFRelease(system);
    return result;
}

static int enroll_vault(SecKeychainRef keychain, const unsigned char *key, UInt32 length, bool requireUnlockStatus) {
    SecKeychainRef selected = keychain;
    SecTrustedApplicationRef trusted = NULL;
    CFArrayRef applications = NULL;
    SecAccessRef access = NULL;
    int result = open_vault(&selected, &trusted, requireUnlockStatus);
    if (result != BROKER_VAULT_OK) goto done;
    const void *onlyBroker[] = {trusted};
    applications = CFArrayCreate(kCFAllocatorDefault, onlyBroker, 1, &kCFTypeArrayCallBacks);
    if (!applications || SecAccessCreate(CFSTR("Factory OpenAI connection"), applications, &access)) {
        result = BROKER_VAULT_UNAVAILABLE;
        goto done;
    }
    SecKeychainAttribute fields[] = {
        {kSecServiceItemAttr, sizeof(BROKER_KEYCHAIN_SERVICE) - 1, (void *)BROKER_KEYCHAIN_SERVICE},
        {kSecAccountItemAttr, sizeof(BROKER_KEYCHAIN_ACCOUNT) - 1, (void *)BROKER_KEYCHAIN_ACCOUNT},
    };
    SecKeychainAttributeList attributes = {2, fields};
    OSStatus status = SecKeychainItemCreateFromContent(kSecGenericPasswordItemClass, &attributes,
        length, key, selected, access, NULL);
    if (status == errSecDuplicateItem) {
        result = BROKER_VAULT_DUPLICATE;
    } else if (status != errSecSuccess) {
        result = BROKER_VAULT_UNAVAILABLE;
    }
done:
    if (access) CFRelease(access);
    if (applications) CFRelease(applications);
    if (trusted) CFRelease(trusted);
    if (selected) CFRelease(selected);
    return result;
}

int broker_vault_enroll(SecKeychainRef keychain, const unsigned char *key, UInt32 length) {
    return enroll_vault(keychain, key, length, true);
}

int broker_vault_enroll_system(const unsigned char *key, UInt32 length) {
    SecKeychainRef system = open_system_keychain();
    if (!system) return BROKER_VAULT_UNAVAILABLE;
    int result = enroll_vault(system, key, length, false);
    CFRelease(system);
    return result;
}

// Remove only the broker's own item from the selected Keychain. A missing
// item is reported separately so a repeated removal is not a failure.
int broker_vault_remove(SecKeychainRef keychain) {
    SecKeychainItemRef item = NULL;
    if (!keychain || SecKeychainSetUserInteractionAllowed(false)) return BROKER_VAULT_UNAVAILABLE;
    OSStatus status = SecKeychainFindGenericPassword(keychain,
        sizeof(BROKER_KEYCHAIN_SERVICE) - 1, BROKER_KEYCHAIN_SERVICE,
        sizeof(BROKER_KEYCHAIN_ACCOUNT) - 1, BROKER_KEYCHAIN_ACCOUNT, NULL, NULL, &item);
    if (status == errSecItemNotFound) return BROKER_VAULT_MISSING;
    int result = BROKER_VAULT_UNAVAILABLE;
    if (status == errSecSuccess && item && SecKeychainItemDelete(item) == errSecSuccess) result = BROKER_VAULT_OK;
    if (item) CFRelease(item);
    return result;
}

int broker_vault_remove_system(void) {
    SecKeychainRef system = open_system_keychain();
    if (!system) return BROKER_VAULT_UNAVAILABLE;
    int result = broker_vault_remove(system);
    CFRelease(system);
    return result;
}
