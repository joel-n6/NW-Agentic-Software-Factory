package control

import (
	"encoding/binary"
	"os"
	"syscall"
	"unsafe"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

// Read from one open directory. The release build disables cgo. Darwin returns
// a uint32 length followed by the 16 UUID bytes for this attribute request.
func stableDirectory(f *os.File, st *syscall.Stat_t) (string, error) {
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &fs); err != nil {
		return "", err
	}
	if unix.ByteSliceToString(fs.Fstypename[:]) != "apfs" {
		return "", nil
	}
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Volattr: unix.ATTR_VOL_INFO | unix.ATTR_VOL_UUID}
	var buf struct {
		Length uint32
		UUID   [16]byte
	}
	_, _, errno := syscall.Syscall6(unix.SYS_FGETATTRLIST, f.Fd(), uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&buf)), unsafe.Sizeof(buf), 0, 0)
	birth := st.Birthtimespec
	if errno != 0 || buf.Length != uint32(unsafe.Sizeof(buf)) || buf.UUID == [16]byte{} || birth.Sec <= 0 || birth.Nsec < 0 || birth.Nsec >= 1e9 {
		return "", os.ErrInvalid
	}
	b := append([]byte("factory-git-apfs-v1/"), buf.UUID[:]...)
	for _, v := range []uint64{st.Ino, uint64(birth.Sec), uint64(birth.Nsec)} {
		b = binary.BigEndian.AppendUint64(b, v)
	}
	return contracts.SHA256(b), nil
}
