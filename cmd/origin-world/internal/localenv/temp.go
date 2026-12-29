package localenv

import (
	"os"
	"path/filepath"
	"strings"
)

func InTemp(dir string) bool {
	resolve := func(path string) string {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return real
		}
		return filepath.Clean(path)
	}
	dir = resolve(dir)
	for _, tmp := range []string{os.TempDir(), os.Getenv("TEMP"), os.Getenv("TMP"), filepath.Join(os.Getenv("SystemRoot"), "Temp")} {
		if tmp == "" || !filepath.IsAbs(tmp) {
			continue
		}
		rel, err := filepath.Rel(resolve(tmp), dir)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
