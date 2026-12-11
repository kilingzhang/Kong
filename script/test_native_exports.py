#!/usr/bin/env python3
"""Tests for native-exports.py, which the Windows build scripts run on their DLLs."""

import contextlib
import importlib.util
import io
import struct
import tempfile
import unittest
from pathlib import Path


def load_checker():
    path = Path(__file__).resolve().parent / "native-exports.py"
    spec = importlib.util.spec_from_file_location("native_exports", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


EXPORTS = load_checker()

GENERATED = (
    'extern "C" fn mygo_Thing_Info(obj: u64) {}\n'
    'extern "C" fn mygo_Thing_Close(obj: u64) {}\n'
)


def windows_library(*names):
    """A PE file with the least native-exports.py reads: one section, whose
    export table names names."""
    image = 0x1000  # where the section is once the library is loaded
    offset = 0x200  # where its bytes are in the file
    section = bytearray(40)  # the export directory, filled in below
    section += bytes(4 * len(names))  # function addresses
    names_at = len(section)
    section += bytes(4 * len(names))  # name addresses
    section += bytes(2 * len(names))  # name ordinals
    section += b"library.dll\0"
    addresses = []
    for name in names:
        addresses.append(image + len(section))
        section += name.encode("ascii") + b"\0"
    for i, address in enumerate(addresses):
        struct.pack_into("<I", section, names_at + 4 * i, address)
    struct.pack_into(
        "<IIHHIIIIIII", section, 0,
        0, 0, 0, 0,
        image + names_at + 6 * len(names),  # the library's own name
        1,
        len(names), len(names),
        image + 40,
        image + names_at,
        image + names_at + 4 * len(names))
    dos = bytearray(0x40)
    dos[:2] = b"MZ"
    struct.pack_into("<I", dos, 0x3C, 0x40)
    coff = struct.pack("<HHIIIHH", 0x8664, 1, 0, 0, 0, 0xF0, 0x2022)
    optional = bytearray(0xF0)
    struct.pack_into("<H", optional, 0, 0x20B)  # PE32+
    struct.pack_into("<I", optional, 108, 16)
    struct.pack_into("<II", optional, 112, image, len(section))
    header = struct.pack(
        "<8sIIIIIIHHI", b".rdata",
        len(section), image, len(section), offset, 0, 0, 0, 0, 0x40000040)
    headers = bytes(dos) + b"PE\0\0" + coff + bytes(optional) + header
    return headers + bytes(offset - len(headers)) + bytes(section)


class TestNativeExports(unittest.TestCase):
    def check(self, library, generated=GENERATED):
        with tempfile.TemporaryDirectory() as tmp:
            dll = Path(tmp) / "Thing.dll"
            source = Path(tmp) / "mygo.rs"
            dll.write_bytes(library)
            source.write_text(generated)
            err = io.StringIO()
            with contextlib.redirect_stderr(err):
                status = EXPORTS.main(["native-exports.py", str(dll), str(source)])
            return status, err.getvalue()

    def test_passes_when_every_declared_function_is_exported(self):
        self.assertEqual(self.check(windows_library("mygo_Thing_Info", "mygo_Thing_Close")), (0, ""))

    def test_names_the_functions_the_library_lacks(self):
        status, output = self.check(windows_library("mygo_Thing_Info"))
        self.assertEqual(status, 1)
        self.assertIn("mygo_Thing_Close", output)
        self.assertNotIn("mygo_Thing_Info\n", output)

    def test_refuses_a_generated_file_that_declares_nothing(self):
        self.assertEqual(self.check(windows_library("mygo_Thing_Info"), "// nothing generated\n")[0], 2)

    def test_refuses_a_file_that_is_no_windows_library(self):
        self.assertEqual(self.check(b"MZ not really a library\0" * 4)[0], 2)


if __name__ == "__main__":
    unittest.main()
