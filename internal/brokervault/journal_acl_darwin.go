//go:build darwin && cgo

package brokervault

/*
#include <stdbool.h>
#include <errno.h>
#include <membership.h>
#include <stdlib.h>
#include <string.h>
#include <sys/acl.h>
#include <sys/stat.h>
#include <unistd.h>

static bool broker_only_reads(int fd) {
    struct stat info;
    if (fstat(fd, &info) || (!S_ISDIR(info.st_mode) && !S_ISREG(info.st_mode))) return false;
    acl_t acl = acl_get_fd_np(fd, ACL_TYPE_EXTENDED);
    // This is an open existing inode; ENOENT denotes an absent extended ACL.
    if (!acl) return errno == ENOENT;

    uuid_t broker;
    bool safe = false;
    if (mbr_uid_to_uuid(geteuid(), broker)) goto done;
    int index = ACL_FIRST_ENTRY;
    acl_entry_t entry;
    while (acl_get_entry(acl, index, &entry) == 0) {
        index = ACL_NEXT_ENTRY;
        acl_tag_t tag;
        if (acl_get_tag_type(entry, &tag)) goto done;
        if (tag == ACL_EXTENDED_DENY) continue;
        if (tag != ACL_EXTENDED_ALLOW) goto done;

        void *principal = acl_get_qualifier(entry);
        bool matches = principal && memcmp(principal, broker, sizeof(broker)) == 0;
        if (principal) acl_free(principal);
        if (!matches) goto done;

        acl_permset_mask_t mask;
        acl_flagset_t flags;
        if (acl_get_permset_mask_np(entry, &mask) ||
            acl_get_flagset_np(entry, &flags)) goto done;
        int inheritsToFiles = acl_get_flag_np(flags, ACL_ENTRY_FILE_INHERIT);
        if (inheritsToFiles < 0) goto done;
        acl_permset_mask_t allowed = ACL_READ_DATA | ACL_READ_ATTRIBUTES | ACL_READ_SECURITY;
        if (S_ISDIR(info.st_mode) && !inheritsToFiles) allowed |= ACL_SEARCH;
        // Check inherited and inherit-only entries as well: the next
        // atomically published intent or receipt must remain protected.
        if (mask & ~allowed) goto done;
    }
    safe = errno == EINVAL;
done:
    acl_free(acl);
    return safe;
}
*/
import "C"

import "os"

// CheckWorkerJournalACL inspects the opened journal inode. The only ACL
// grants it permits are read-only permissions for this broker account.
func CheckWorkerJournalACL(file *os.File) bool {
	return bool(C.broker_only_reads(C.int(file.Fd())))
}
