//go:build darwin && cgo

package brokervault

/*
#include <stdbool.h>
#include <errno.h>
#include <membership.h>
#include <pwd.h>
#include <string.h>
#include <sys/acl.h>
#include <sys/stat.h>
#include <unistd.h>

static acl_t controller_traversal_acl(uid_t uid) {
    struct passwd account, *found = NULL;
    char buffer[16384];
    uuid_t uuid;
    id_t identity;
    int kind;
    if (getpwuid_r(uid, &account, buffer, sizeof(buffer), &found) || !found ||
        mbr_uid_to_uuid(uid, uuid) || mbr_uuid_to_id(uuid, &identity, &kind) ||
        kind != ID_TYPE_UID || identity != uid) return NULL;

    acl_t acl = acl_init(1);
    acl_entry_t entry;
    if (!acl) return NULL;
    if (acl_create_entry(&acl, &entry) || acl_set_tag_type(entry, ACL_EXTENDED_ALLOW) ||
        acl_set_qualifier(entry, uuid) || acl_set_permset_mask_np(entry, ACL_SEARCH)) {
        acl_free(acl);
        return NULL;
    }
    return acl;
}

static bool exact_traversal_acl(acl_t actual, acl_t expected) {
    unsigned char left[256], right[256];
    ssize_t size = acl_size(expected);
    // A byte-for-byte comparison of the public serialization also checks
    // unexpected ACL flags, ACE flags, and inheritance.
    return size > 0 && (size_t)size <= sizeof(left) && acl_size(actual) == size &&
        acl_copy_ext(left, actual, size) == size && acl_copy_ext(right, expected, size) == size &&
        memcmp(left, right, size) == 0;
}

static bool broker_socket_traversal_acl(int fd, uid_t controller, bool install) {
    uid_t broker = geteuid();
    struct stat info;
    if (broker == 0 || controller == 0 || controller == broker || fstat(fd, &info) ||
        !S_ISDIR(info.st_mode) || info.st_uid != broker || (info.st_mode & 07777) != 0700) return false;

    acl_t expected = controller_traversal_acl(controller);
    if (!expected) return false;
    acl_t actual = acl_get_fd_np(fd, ACL_TYPE_EXTENDED);
    if (!actual && errno == ENOENT && install && !acl_set_fd_np(fd, expected, ACL_TYPE_EXTENDED)) {
        actual = acl_get_fd_np(fd, ACL_TYPE_EXTENDED);
    }
    bool ok = actual && exact_traversal_acl(actual, expected);
    if (actual) acl_free(actual);
    acl_free(expected);
    return ok;
}
*/
import "C"

import (
	"errors"
	"os"
)

// GrantBrokerSocketTraversal adds search access for one nonroot controller to
// an already-open, broker-owned 0700 directory. It refuses to replace an ACL.
// Provisioning must serialize configuration of this directory.
func GrantBrokerSocketTraversal(dir *os.File, controllerUID uint32) error {
	if !socketTraversalACL(dir, controllerUID, true) {
		return errors.New("cannot set the exact controller traversal ACL on the broker socket directory")
	}
	return nil
}

// CheckBrokerSocketTraversal verifies the complete ACL on the open directory.
// Callers open the directory without following links to the protected path.
func CheckBrokerSocketTraversal(dir *os.File, controllerUID uint32) bool {
	return socketTraversalACL(dir, controllerUID, false)
}

func socketTraversalACL(dir *os.File, controllerUID uint32, install bool) bool {
	if dir == nil {
		return false
	}
	conn, err := dir.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	err = conn.Control(func(fd uintptr) {
		ok = bool(C.broker_socket_traversal_acl(C.int(fd), C.uid_t(controllerUID), C.bool(install)))
	})
	return err == nil && ok
}
