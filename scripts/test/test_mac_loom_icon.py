#!/usr/bin/env python3
"""The Loom Mac app's .icns holds only entries macOS reads as PNG for an app's icon.

The entries icp4, icp5 and icp6 (16, 32 and 64 px) hold a PNG too, but the icon service behind the Finder and the Dock
draws a PNG in them as noise at small sizes on a 1x display. ic11 and ic12 carry 32 and 64 px instead, and 16 px is
scaled from them.
"""
import re
import struct
import unittest
from pathlib import Path

MAC = Path(__file__).resolve().parents[2] / "apple/Mac"
UNREADABLE = {"icp4", "icp5", "icp6"}


def entries(data):
    at, out = 8, []
    while at < len(data):
        kind, size = struct.unpack(">4sI", data[at:at + 8])
        out.append((kind.decode(), data[at + 8:at + size]))
        at += size
    return out


class LoomIcon(unittest.TestCase):
    def test_the_icon_holds_no_entry_the_finder_draws_as_noise(self):
        data = (MAC / "Resources/PersonaLoom.icns").read_bytes()
        self.assertEqual((data[:4], struct.unpack(">I", data[4:8])[0]), (b"icns", len(data)))
        found = entries(data)
        self.assertEqual(UNREADABLE & {kind for kind, _ in found}, set())
        self.assertTrue(all(body.startswith(b"\x89PNG\r\n\x1a\n") for _, body in found))
        widths = {struct.unpack(">I", body[16:20])[0] for _, body in found}
        self.assertEqual(widths, {32, 64, 128, 256, 512, 1024})

    def test_the_script_writes_the_entries_the_icon_has(self):
        script = (MAC / "scripts/make-icon.py").read_text()
        listed = re.findall(r'\(b"(ic\w\w)", \d+\)', script)
        self.assertEqual(listed, [kind for kind, _ in entries((MAC / "Resources/PersonaLoom.icns").read_bytes())])


if __name__ == "__main__":
    unittest.main()
