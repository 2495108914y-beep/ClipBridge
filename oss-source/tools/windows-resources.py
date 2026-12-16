#!/usr/bin/env python3
"""Deterministic resource-only AMD64 PE/COFF from the repo's icon and manifest."""
import argparse
import re
import struct
from pathlib import Path


def pack(fmt, *data):
    return struct.pack("<" + fmt, *data)


def align(data):
    return data + bytes(-len(data) % 4)


def u16(s):
    return (s + "\x00").encode("utf-16le")


def version_node(key, kind=0, value=b"", children=()):
    size = len(value) // 2 if kind else len(value)
    body = align(pack("HHH", 0, size, kind) + u16(key)) + value
    for child in children:
        body = align(body) + child
    return pack("H", len(body)) + body[2:]


def version_data(fields):
    a, b, c = fields
    numeric = (a << 16 | b, c << 16)
    base = pack("13I", 0xFEEF04BD, 0x00010000, *numeric, *numeric,
                0x3F, 0, 0x00040004, 1, 0, 0, 0)
    version = f"{a}.{b}.{c}.0"
    attributes = {
        "FileDescription": "ClipBridge", "FileVersion": version,
        "InternalName": "ClipBridge", "OriginalFilename": "ClipBridge-Windows-x64.exe",
        "ProductName": "ClipBridge", "ProductVersion": version,
    }
    table = version_node("040904B0", 1, children=[
        version_node(key, 1, u16(val)) for key, val in sorted(attributes.items())
    ])
    return version_node("VS_VERSION_INFO", 0, base, [
        version_node("StringFileInfo", 1, children=[table]),
        version_node("VarFileInfo", 1, children=[
            version_node("Translation", 0, pack("HH", 0x0409, 0x04B0))
        ]),
    ])


def icons(ico):
    zero, kind, count = struct.unpack_from("<HHH", ico, 0)
    if zero or kind != 1 or not 1 <= count <= 64 or len(ico) < 6 + 16 * count:
        raise ValueError("invalid icon header")
    source = {}
    group = bytearray(pack("HHH", 0, 1, count))
    for i in range(count):
        p = 6 + 16 * i
        width, height, colors, reserved, planes, bpp, size, offset = struct.unpack_from("<BBBBHHII", ico, p)
        if reserved or not size or offset < 6 + 16 * count or offset + size > len(ico):
            raise ValueError("invalid icon entry")
        icon_id = i + 3
        source[icon_id] = ico[offset:offset + size]
        group += pack("BBBBHHIH", width, height, colors, 0, planes, bpp, size, icon_id)
    return source, bytes(group)


def resource_coff(resources):
    sect = bytearray()
    leaf_records = []

    def directory(items):
        entries = sorted(items.items())
        pos = len(sect)
        sect.extend(pack("IIHHHH", 0, 0, 0, 0, 0, len(entries)))
        sect.extend(bytes(8 * len(entries)))
        for i, (key, child) in enumerate(entries):
            if isinstance(child, dict):
                offset = directory(child) | 0x80000000
            else:
                offset = len(sect)
                sect.extend(bytes(16))
                leaf_records.append((offset, child))
            struct.pack_into("<II", sect, pos + 16 + 8 * i, key, offset)
        return pos

    directory({typ: {name: {0x409: blob} for name, blob in names.items()}
               for typ, names in resources.items()})
    rel = bytearray()
    for leaf, blob in leaf_records:
        struct.pack_into("<IIII", sect, leaf, len(sect), len(blob), 0, 0)
        sect.extend(align(blob))
        rel.extend(pack("IIH", leaf, 0, 0x0003))  # IMAGE_REL_AMD64_ADDR32NB
    start = 60
    symbol = start + len(sect) + len(rel)
    name = b".rsrc\0\0\0"
    obj = pack("HHIIIHH", 0x8664, 1, 0, symbol, 1, 0, 0x0104)
    obj += name + pack("IIIIIIHHI", 0, 0, len(sect), start, start + len(sect),
                       0, len(leaf_records), 0, 0x40300040)
    sym = name + pack("IHHBB", 0, 1, 0, 3, 0)
    return obj + sect + rel + sym + pack("I", 4)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--windows-dir", type=Path, default=Path(__file__).resolve().parents[1] / "windows")
    ap.add_argument("--out", required=True, type=Path)
    args = ap.parse_args()
    base = args.windows_dir
    go = (base / "update_candidate.go").read_text(encoding="utf-8")
    version = re.search(r'\bwindowsVersion\s*=\s*"(\d+)\.(\d+)\.(\d+)"', go)
    if not version:
        raise ValueError("missing Windows version")
    nums = tuple(int(n) for n in version.groups())
    build = re.search(r'\bwindowsBuild\s+int64\s*=\s*(\d+)\b', go)
    if not build or max(nums) > 99 or int(build[1]) != nums[0] * 10000 + nums[1] * 100 + nums[2]:
        raise ValueError("Windows build and version disagree")
    manifest = (base / "app.manifest").read_bytes().replace(b"\r\n", b"\n")
    expected = ("version=\"" + ".".join(version.groups()) + ".0\"").encode()
    if manifest.count(expected) != 1 or b"ClipBridge.Desktop" not in manifest:
        raise ValueError("application manifest and Windows version disagree")
    image, group = icons((base / "app.ico").read_bytes())
    args.out.write_bytes(resource_coff({3: image, 14: {2: group},
                                         16: {1: version_data(nums)}, 24: {1: manifest}}))


if __name__ == "__main__":
    main()
