package windowstate

import (
	"io/fs"
	"syscall"
)

// ctimeOf returns the inode change time (chmod moves it) as nanoseconds.
func ctimeOf(fi fs.FileInfo) int64 { return fi.Sys().(*syscall.Stat_t).Ctimespec.Nano() }
