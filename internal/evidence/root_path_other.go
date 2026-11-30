//go:build !windows

package evidence

import "os"

func readableRootPath(path string, _ os.FileInfo) string { return path }
