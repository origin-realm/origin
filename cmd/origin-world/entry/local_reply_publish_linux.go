package entry

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openLocalReplyDirectory(dir, want string) (localReplyDirectory, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return localReplyDirectory{}, err
	}
	handle := os.NewFile(uintptr(fd), dir)
	info, err := handle.Stat()
	if err != nil {
		_ = handle.Close()
		return localReplyDirectory{}, err
	}
	id, err := localDecisionPhysicalID(handle, info)
	if err != nil || id != want {
		_ = handle.Close()
		return localReplyDirectory{}, errReplyLocation
	}
	return localReplyDirectory{
		create: func(name string) (*os.File, error) {
			file, err := unix.Openat(fd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
			if err != nil {
				return nil, err
			}
			return os.NewFile(uintptr(file), name), nil
		},
		rename: func(old, name string) error {
			return renameLocalReplyNoReplace(fd, old, name, handle.Sync)
		},
		remove:  func(name string) error { return unix.Unlinkat(fd, name, 0) },
		release: func() { _ = handle.Close() },
	}, nil
}

func renameLocalReplyNoReplace(fd int, old, name string, syncDirectory func() error) error {
	if err := unix.Renameat2(fd, old, fd, name, unix.RENAME_NOREPLACE); err != nil {
		return classifyLinuxReplyRenameFailure(err)
	}
	if err := syncDirectory(); err != nil {
		return localReplyPublishSyncUnknown
	}
	return nil
}

// EINVAL means the selected operation was refused; it does not identify
// the filesystem, mount type, or exact cause.
func classifyLinuxReplyRenameFailure(err error) error {
	switch {
	case errors.Is(err, unix.EEXIST):
		return localReplyPublishOccupied
	case errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EOPNOTSUPP), errors.Is(err, unix.EINVAL):
		return localReplyPublishUnsupported
	default:
		return localReplyPublishRenameUnknown
	}
}
