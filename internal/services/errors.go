package services

import (
	"errors"
	"io/fs"
)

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
