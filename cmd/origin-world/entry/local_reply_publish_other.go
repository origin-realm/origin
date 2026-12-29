//go:build !linux && !windows

package entry

func openLocalReplyDirectory(_, _ string) (localReplyDirectory, error) {
	// Never substitute an overwriting rename or leave a second hard link
	// behind merely to send an optional reply receipt.
	return localReplyDirectory{}, bad("This platform does not support this atomic no-clobber publication; you can still carry it by hand using the original method at an approved reply destination")
}
