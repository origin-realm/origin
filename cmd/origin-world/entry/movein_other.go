//go:build !windows

package entry

import "context"

func (l *localResidence) pinMoveIn(_ moveInFiles) (func(), error) {
	return nil, moveInNoTool
}

func (l *localResidence) moveInChild(context.Context, moveInConsent, string) error {
	return moveInNoTool
}
