package entry

import (
	"errors"
	"os"
	"path/filepath"
)

func openLocalReplyDirectory(dir, want string) (localReplyDirectory, error) {
	release, err := pinHumanSeatStateDirectory(dir, false)
	if err != nil {
		return localReplyDirectory{}, err
	}
	id, err := localHandoffDropID(dir)
	if err != nil || id != want {
		release()
		return localReplyDirectory{}, errReplyLocation
	}
	return localReplyDirectory{
		create: func(name string) (*os.File, error) {
			return os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		},
		rename: func(old, name string) error {
			err := moveHumanSeatFile(filepath.Join(dir, old), filepath.Join(dir, name), humanSeatWriteThrough)
			switch {
			case err == nil:
				return nil
			case errors.Is(err, os.ErrExist):
				return localReplyPublishOccupied
			default:
				return localReplyPublishRenameUnknown
			}
		},
		remove:  func(name string) error { return os.Remove(filepath.Join(dir, name)) },
		release: release,
	}, nil
}
