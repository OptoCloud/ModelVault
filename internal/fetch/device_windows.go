package fetch

import "golang.org/x/sys/windows"

func diskSpace(root string) (int64, int64, error) {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0, 0, err
	}
	var avail, total uint64
	err = windows.GetDiskFreeSpaceEx(p, &avail, &total, nil)
	return int64(avail), int64(total), err
}

func SameDevice(a, b string) bool {
	volume := func(path string) string {
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return ""
		}
		var buf [windows.MAX_PATH]uint16
		if windows.GetVolumePathName(p, &buf[0], uint32(len(buf))) != nil {
			return ""
		}
		return windows.UTF16ToString(buf[:])
	}
	v := volume(a)
	return v != "" && v == volume(b)
}
