#include <Security/Security.h>

// The signing identifier is also the Keychain service. Never look up the
// legacy item from a build with a team-wide designated requirement.
// The optional trial build uses new items. Never replace the installed
// supervised identities or require an ACL change to roll back.
#if defined(NWAF_SERVICE_DEVELOPER_ID) && defined(NWAF_READER_TRIAL)
#error "Select only one service identity"
#elif defined(FACTORY_ACCEPTANCE_SERVICE) && defined(NWAF_SERVICE_DEVELOPER_ID)
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.acceptance-service.developer-id"
#define BROKER_KEYCHAIN_ACCOUNT "independent-acceptance-ed25519-developer-id"
#define BROKER_KEYCHAIN_LABEL "Factory Developer ID acceptance"
#elif defined(FACTORY_REVIEW_SERVICE) && defined(NWAF_SERVICE_DEVELOPER_ID)
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.review-service.developer-id"
#define BROKER_KEYCHAIN_ACCOUNT "review-attestation-ed25519-developer-id"
#define BROKER_KEYCHAIN_LABEL "Factory Developer ID review"
#elif defined(FACTORY_ACCEPTANCE_SERVICE) && defined(NWAF_READER_TRIAL)
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.acceptance-service.trial"
#define BROKER_KEYCHAIN_ACCOUNT "independent-acceptance-ed25519-trial"
#define BROKER_KEYCHAIN_LABEL "Factory trial acceptance"
#elif defined(FACTORY_REVIEW_SERVICE) && defined(NWAF_READER_TRIAL)
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.review-service.trial"
#define BROKER_KEYCHAIN_ACCOUNT "review-attestation-ed25519-trial"
#define BROKER_KEYCHAIN_LABEL "Factory trial review"
#elif defined(FACTORY_ACCEPTANCE_SERVICE)
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.acceptance-service"
#define BROKER_KEYCHAIN_ACCOUNT "independent-acceptance-ed25519-v1"
#define BROKER_KEYCHAIN_LABEL "Factory acceptance reviewer"
#elif defined(FACTORY_REVIEW_SERVICE)
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.review-service"
#define BROKER_KEYCHAIN_ACCOUNT "review-attestation-ed25519-v1"
#define BROKER_KEYCHAIN_LABEL "Factory review service"
#else
#define BROKER_KEYCHAIN_LABEL "Factory OpenAI connection"
#ifdef FACTORY_DEVELOPER_ID
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.credential-broker.developer-id"
#else
#define BROKER_KEYCHAIN_SERVICE "org.nwagentic.software-factory.credential-broker"
#endif
#define BROKER_KEYCHAIN_ACCOUNT "openai-api-key"
#endif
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
