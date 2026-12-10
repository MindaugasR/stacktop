package services

import (
	"errors"
	"io/fs"
)

// ErrNotRegular means a log path is a pipe, terminal or device: in a container
// the web server's log is often a symlink to /dev/stdout. Nobody else can read
// those bytes, so there is nothing to tail.
var ErrNotRegular = errors.New("not a regular file (a pipe or the container's stdout?): point the log at a real file")

// DescribeFileError turns a file error into a short message with a hint, for
// module status lines (SPEC §11: missing permissions become Warn with a hint).
func DescribeFileError(path string, err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return path + ": permission denied (add the user to the adm group)"
	case errors.Is(err, fs.ErrNotExist):
		return path + ": not found"
	}
	return path + ": " + err.Error()
}
