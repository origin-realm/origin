//go:build !windows

package localenv

import "os"

func localWorkspaceVolume(string) bool { return true }

func workspaceReparse(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func installedSlotFact(string, bool) string { return "" }

func installedSlotWorkFact(string) string { return "" }
