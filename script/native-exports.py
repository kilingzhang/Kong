#!/usr/bin/env python3
"""Check that a Windows DLL built by mygo exports what its implementation declares.

  native-exports.py <DLL> <mygo.rs>

Go calls the implementation of a native module through the functions mygo
generates into mygo.rs, by name, and only once the call is made. A DLL built
before a function was added therefore loads, and the program fails at the
call with "has no mygo_<module>_<function>". The Windows build scripts run
this on every DLL they ship, so that such a library fails the build instead.

The exit status is 1 when the DLL lacks a function, and 2 when the files are
not what this script expects.
"""

import re
import struct
import sys
from pathlib import Path

FUNCTION = re.compile(r'extern "C" fn (mygo_\w+)\(')


def exports(path):
    """The names in the export table of the PE file at path."""
    with open(path, "rb") as f:
        data = f.read()

    def u16(offset):
        return struct.unpack_from("<H", data, offset)[0]

    def u32(offset):
        return struct.unpack_from("<I", data, offset)[0]

    header = u32(0x3C)
    if data[header:header + 4] != b"PE\0\0":
        raise ValueError(f"{path} is not a Windows library")
    optional = header + 24
    # PE32+ has 16 more bytes before its data directories than PE32.
    directories = optional + (112 if u16(optional) == 0x20B else 96)
    sections = optional + u16(header + 20)

    def offset(rva):
        """The file offset of the address rva, which is relative to the image."""
        for i in range(u16(header + 6)):
            section = sections + 40 * i
            start = u32(section + 12)
            size = max(u32(section + 8), u32(section + 16))
            if start <= rva < start + size:
                return u32(section + 20) + rva - start
        raise ValueError(f"{path}: address {rva:#x} is in no section")

    export = offset(u32(directories))
    names = offset(u32(export + 32))
    found = set()
    for i in range(u32(export + 24)):
        start = offset(u32(names + 4 * i))
        found.add(data[start:data.index(b"\0", start)].decode("ascii"))
    return found


def main(argv):
    if len(argv) != 3:
        print(f"usage: {Path(argv[0]).name} <DLL> <mygo.rs>", file=sys.stderr)
        return 2
    dll, generated = argv[1], argv[2]
    with open(generated, encoding="utf-8") as f:
        declared = set(FUNCTION.findall(f.read()))
    if not declared:
        print(f"{generated} declares no extern \"C\" fn mygo_*: "
              "native-exports.py does not know this layout", file=sys.stderr)
        return 2
    try:
        exported = exports(dll)
    except (OSError, ValueError, struct.error) as error:
        print(f"error: cannot read the exports of {dll}: {error}", file=sys.stderr)
        return 2
    missing = sorted(declared - exported)
    if not missing:
        return 0
    print(f"error: {dll} lacks {len(missing)} of the {len(declared)} functions "
          f"{generated} declares, so it was built from other sources:", file=sys.stderr)
    for name in missing:
        print(f"  {name}", file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
