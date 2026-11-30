package evidence

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// A handle resolves redirected ancestors without opening each of them.
// Use the same spelling for default and explicitly configured roots so the
// session key and content-addressed snapshots survive a change of entry point.
func readableRootPath(path string, info os.FileInfo) string {
	f, err := os.Open(path)
	if err != nil {
		return path
	}
	defer f.Close()
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil || n == 0 {
			return path
		}
		if int(n) >= len(buf) {
			buf = make([]uint16, int(n)+1)
			continue
		}
		resolved := windows.UTF16ToString(buf[:n])
		if unc, ok := strings.CutPrefix(resolved, `\\?\UNC\`); ok {
			resolved = `\\` + unc
		} else if drive, ok := strings.CutPrefix(resolved, `\\?\`); ok && len(drive) >= 3 && drive[1] == ':' {
			resolved = drive
		}
		if actual, err := os.Stat(resolved); err == nil && os.SameFile(info, actual) {
			return resolved
		}
		return path
	}
}
