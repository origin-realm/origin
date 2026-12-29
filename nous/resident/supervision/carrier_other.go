//go:build !windows

package supervision

import "os"

func openCarrier(path string) (*os.File, error)  { return os.Open(path) }
func publishServiceAnchor(from, to string) error { return os.Rename(from, to) }
