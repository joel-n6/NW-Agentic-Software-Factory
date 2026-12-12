//go:build darwin && cgo

// Package apfs reads a stable identity from an open macOS directory.
package apfs

/*
#include <sys/attr.h>
#include <sys/mount.h>
#include <sys/stat.h>
#include <uuid/uuid.h>
#include <string.h>
#include <unistd.h>

// Read all attributes from the same descriptor. Device numbers are assigned
// at mount time and cannot identify an APFS volume across a reboot.
static int broker_identity(int fd, char *uuid, uint64_t *ino, int64_t *sec, int64_t *ns) {
    struct stat st;
    struct statfs fs;
    struct attrlist attrs = {.bitmapcount = ATTR_BIT_MAP_COUNT,
                             .volattr = ATTR_VOL_INFO | ATTR_VOL_UUID};
    struct { uint32_t length; uuid_t value; } volume = {0};
    if (fstat(fd, &st) || !S_ISDIR(st.st_mode) || fstatfs(fd, &fs) ||
        strcmp(fs.f_fstypename, "apfs") ||
        fgetattrlist(fd, &attrs, &volume, sizeof(volume), 0) ||
        volume.length != sizeof(volume) || uuid_is_null(volume.value) ||
        !st.st_ino || st.st_birthtimespec.tv_sec <= 0 ||
        st.st_birthtimespec.tv_nsec < 0 || st.st_birthtimespec.tv_nsec >= 1000000000)
        return 0;
    uuid_unparse_lower(volume.value, uuid);
    *ino = st.st_ino;
    *sec = st.st_birthtimespec.tv_sec;
    *ns = st.st_birthtimespec.tv_nsec;
    return 1;
}
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func Digest(root *os.Root) (string, error) {
	f, err := root.Open(".")
	if err != nil {
		return "", os.ErrInvalid
	}
	defer f.Close()
	var uuid [37]C.char
	var ino C.uint64_t
	var sec, ns C.int64_t
	ok := C.broker_identity(C.int(f.Fd()), &uuid[0], &ino, &sec, &ns)
	runtime.KeepAlive(f)
	if ok != 1 {
		return "", os.ErrInvalid
	}
	return contracts.SHA256([]byte(fmt.Sprintf("factory-broker-apfs-v1/%s/%d/%d/%d", C.GoString(&uuid[0]), ino, sec, ns))), nil
}
