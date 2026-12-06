//go:build !darwin || !cgo

package brokervault

import "os"

// A different account may read a broker journal only where the complete
// filesystem access policy can be checked and bound to the open inode.
func CheckWorkerJournalACL(*os.File) bool { return false }
