//go:build linux

package wsfsmount_test

import (
	"bytes"
	"encoding/binary"
)

// rawDirentNames reads the names out of what getdents64 returned. The entry
// on Linux is: inode (8), offset (8), length (2), type (1), then the name.
func rawDirentNames(buf []byte) []string {
	var names []string
	for len(buf) >= 20 {
		recLen := int(binary.LittleEndian.Uint16(buf[16:18]))
		if recLen < 20 || recLen > len(buf) {
			break
		}
		name := buf[19:recLen]
		if end := bytes.IndexByte(name, 0); end >= 0 {
			name = name[:end]
		}
		names = append(names, string(name))
		buf = buf[recLen:]
	}
	return names
}
