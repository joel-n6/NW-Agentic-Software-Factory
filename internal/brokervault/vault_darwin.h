#include <Security/Security.h>

#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.credential-broker"
#define BROKER_KEYCHAIN_ACCOUNT "openai-api-key"
#define BROKER_KEY_MAX_BYTES 500

enum BrokerVaultStatus {
    BROKER_VAULT_OK,
    BROKER_VAULT_SIGNATURE,
    BROKER_VAULT_UNAVAILABLE,
    BROKER_VAULT_POLICY,
    BROKER_VAULT_DUPLICATE,
    BROKER_VAULT_INVALID_KEY,
    BROKER_VAULT_MISSING,
};

int broker_vault_read(SecKeychainRef keychain, unsigned char *key, UInt32 *length);
int broker_vault_read_system(unsigned char *key, UInt32 *length);
int broker_vault_enroll(SecKeychainRef keychain, const unsigned char *key, UInt32 length);
int broker_vault_enroll_system(const unsigned char *key, UInt32 length);
int broker_vault_remove(SecKeychainRef keychain);
int broker_vault_remove_system(void);
bool broker_filesystem_acl_safe(const char *path, bool allowDeny);
bool broker_private_file_acl_safe(int fd);
bool broker_keychain_access_matches(SecAccessRef access, SecTrustedApplicationRef trusted);
