package worker

import (
	"errors"
	"os"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

var errBrokerJournal = contracts.Reject(contracts.CodeConflict, "broker worker journal changed or lacks verified read-only access")

type brokerJournal struct {
	entries []brokerJournalEntry
	intent  *os.File
	receipt *os.File
}

type brokerJournalEntry struct {
	file      *os.File
	parentFD  int
	name      string
	original  unix.Stat_t
	directory bool
}

func pinBrokerJournal(root *os.Root, j *journal, ref contracts.LaunchRef, rootInfo os.FileInfo, inspectACL func(*os.File) bool) (*brokerJournal, error) {
	key, err := stepKey(ref)
	if err != nil {
		return nil, err
	}
	pinned := &brokerJournal{}
	complete := false
	defer func() {
		if !complete {
			pinned.close()
		}
	}()
	pin := func(file *os.File, parentFD int, name string, directory bool, limit int64) error {
		entry, err := pinBrokerJournalEntry(file, parentFD, name, directory, j.owner, limit, inspectACL)
		if err != nil {
			if file != j.lock {
				file.Close()
			}
			return err
		}
		pinned.entries = append(pinned.entries, entry)
		return nil
	}
	rootFile, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	current, err := rootFile.Stat()
	if err != nil || !os.SameFile(rootInfo, current) {
		rootFile.Close()
		return nil, errBrokerJournal
	}
	if err := pin(rootFile, unix.AT_FDCWD, root.Name(), true, 0); err != nil {
		return nil, err
	}
	stepFile, err := j.dir.Open(".")
	if err != nil {
		return nil, err
	}
	if err := pin(stepFile, int(rootFile.Fd()), key, true, 0); err != nil {
		return nil, err
	}
	stepFD := int(stepFile.Fd())
	if err := pin(j.lock, stepFD, "lock", false, 0); err != nil {
		return nil, err
	}
	for _, target := range []struct {
		name  string
		limit int64
		file  **os.File
	}{
		{intentFile, jsoninput.MaxDraftRepairBytes, &pinned.intent},
		{receiptFile, jsoninput.MaxBytes, &pinned.receipt},
	} {
		fd, err := unix.Openat(stepFD, target.name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		file := os.NewFile(uintptr(fd), target.name)
		if err := pin(file, stepFD, target.name, false, target.limit); err != nil {
			return nil, err
		}
		*target.file = file
	}
	complete = true
	return pinned, nil
}

func pinBrokerJournalEntry(file *os.File, parentFD int, name string, directory bool, owner uint32, limit int64, inspectACL func(*os.File) bool) (brokerJournalEntry, error) {
	entry := brokerJournalEntry{file: file, parentFD: parentFD, name: name, directory: directory}
	var snapshot unix.Stat_t
	if unix.Fstat(int(file.Fd()), &snapshot) != nil || snapshot.Uid != owner {
		return entry, errBrokerJournal
	}
	flags, err := unix.FcntlInt(file.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_RDONLY {
		return entry, errBrokerJournal
	}
	if directory {
		if snapshot.Mode&unix.S_IFMT != unix.S_IFDIR || snapshot.Mode&0o777 != 0o700 {
			return entry, errBrokerJournal
		}
	} else if snapshot.Mode&unix.S_IFMT != unix.S_IFREG ||
		snapshot.Mode&0o077 != 0 || snapshot.Nlink != 1 ||
		snapshot.Size < 0 || snapshot.Size > limit {
		return entry, errBrokerJournal
	}
	entry.original = snapshot
	// Pin the name before and after permission and ACL inspection. Only
	// the same read-only descriptor can supply the record bytes later.
	if !entry.readOnly(inspectACL) {
		return entry, errBrokerJournal
	}
	return entry, nil
}

func (e brokerJournalEntry) readOnly(inspectACL func(*os.File) bool) bool {
	if !e.unchanged() {
		return false
	}
	access := unix.Faccessat(e.parentFD, e.name, unix.W_OK, unix.AT_EACCESS)
	return (errors.Is(access, unix.EACCES) || errors.Is(access, unix.EPERM)) &&
		inspectACL(e.file) && e.unchanged()
}

func (e brokerJournalEntry) unchanged() bool {
	var current, named unix.Stat_t
	return unix.Fstat(int(e.file.Fd()), &current) == nil &&
		unix.Fstatat(e.parentFD, e.name, &named, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		e.matches(current) && e.matches(named)
}

func (e brokerJournalEntry) matches(stat unix.Stat_t) bool {
	pin := e.original
	if stat.Dev != pin.Dev || stat.Ino != pin.Ino || stat.Mode != pin.Mode || stat.Uid != pin.Uid || stat.Gid != pin.Gid {
		return false
	}
	// Other work may create sibling steps. Directory content changes do
	// not alter a pinned directory's identity or read-only access.
	return e.directory || (stat.Nlink == 1 && stat.Size == pin.Size && stat.Mtim == pin.Mtim && stat.Ctim == pin.Ctim)
}

func (j *brokerJournal) read(name string, out any) error {
	switch name {
	case intentFile:
		return decodeJournalFile(j.intent, name, out)
	case receiptFile:
		return decodeJournalFile(j.receipt, name, out)
	default:
		return errBrokerJournal
	}
}

func (j *brokerJournal) verify(inspectACL func(*os.File) bool) error {
	for _, entry := range j.entries {
		if !entry.readOnly(inspectACL) {
			return errBrokerJournal
		}
	}
	for _, entry := range j.entries {
		if !entry.unchanged() {
			return errBrokerJournal
		}
	}
	return nil
}

func (j *brokerJournal) close() {
	for _, entry := range j.entries {
		// The enclosing journal owns the held lock through reservation.
		if entry.name != "lock" {
			_ = entry.file.Close()
		}
	}
}
