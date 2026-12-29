package entry

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
)

type localReplyDirectory struct {
	create  func(string) (*os.File, error)
	rename  func(string, string) error
	remove  func(string) error
	release func()
}

// These phases describe this invocation, not the contents of a final name
// somebody else might have created. They deliberately carry no OS detail.
type localReplyPublishFailure string

const (
	localReplyPublishNotStaged     localReplyPublishFailure = "reply publication not staged"
	localReplyPublishOccupied      localReplyPublishFailure = "reply publication name occupied"
	localReplyPublishUnsupported   localReplyPublishFailure = "safe reply rename unavailable"
	localReplyPublishRenameUnknown localReplyPublishFailure = "reply rename not confirmed"
	localReplyPublishSyncUnknown   localReplyPublishFailure = "reply directory sync not confirmed"
)

func (failure localReplyPublishFailure) Error() string { return string(failure) }

// Stage a closed, durable ordinary file under the selected original directory.
// The generation is taken before the no-replace rename so the private stub can
// precede publication without adopting somebody else's identical bytes.
func (dir localReplyDirectory) stage(body []byte) (name, generation string, err error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", "", err
	}
	name = ".reply-" + hex.EncodeToString(nonce[:]) + ".tmp"
	file, err := dir.create(name)
	if err != nil {
		return "", "", err
	}
	_, err = file.Write(body)
	if err == nil {
		err = file.Sync()
	}
	if err == nil {
		var info os.FileInfo
		info, err = file.Stat()
		if err == nil {
			generation, err = localPhysicalIdentity(file, info)
		}
	}
	if err = errors.Join(err, file.Close()); err != nil {
		_ = dir.remove(name)
		return "", "", err
	}
	return name, generation, nil
}

func (dir localReplyDirectory) publish(name string, body []byte) error {
	temp, _, err := dir.stage(body)
	if err != nil {
		return localReplyPublishNotStaged
	}
	defer dir.remove(temp)
	return dir.rename(temp, name)
}
