//go:build !windows

package fetch

import "syscall"

// SameDevice reports whether two paths are on one filesystem, which hardlinks need.
func SameDevice(a, b string) bool {
	var sa, sb syscall.Stat_t
	if syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil {
		return false
	}
	return sa.Dev == sb.Dev
}

func diskSpace(root string) (int64, int64, error) {
	var st syscall.Statfs_t
	err := syscall.Statfs(root, &st)
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), err
}
