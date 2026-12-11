//go:build darwin

package wsfsmount_test

import "encoding/binary"

// rawDirentNames reads the names out of what getdirentries returned. The
// entry on macOS is: inode (8), seek offset (8), length (2), name length
// (2), type (1), then the name.
func rawDirentNames(buf []byte) []string {
	var names []string
	for len(buf) >= 21 {
		recLen := int(binary.LittleEndian.Uint16(buf[16:18]))
		nameLen := int(binary.LittleEndian.Uint16(buf[18:20]))
		if recLen < 21+nameLen || recLen > len(buf) {
			break
		}
		names = append(names, string(buf[21:21+nameLen]))
		buf = buf[recLen:]
	}
	return names
}
