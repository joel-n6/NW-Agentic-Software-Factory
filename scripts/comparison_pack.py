"""Bound objects in a reviewed Git bundle before an evaluator imports it."""

import hashlib
from pathlib import Path
import struct
import zlib


MAX_PACK_OBJECTS = 4096
MAX_EXPANDED_BYTES = 192 * 1024 * 1024
MAX_OBJECT_BYTES = 128 * 1024 * 1024
MAX_BUNDLE_HEADER_BYTES = 8192
BLOCK_BYTES = 65536


def expect_bytes(source, count):
    data = source.read(count)
    if len(data) != count:
        raise ValueError("The comparison bundle ended unexpectedly.")
    return data


def object_header(source):
    value = expect_bytes(source, 1)[0]
    object_type = (value >> 4) & 7
    size = value & 15
    for shift in range(4, 32, 7):
        if value < 128:
            return object_type, size
        value = expect_bytes(source, 1)[0]
        size |= (value & 127) << shift
    if value >= 128:
        raise ValueError("A comparison bundle object header exceeds the size limit.")
    return object_type, size


def offset_reference(source):
    for _ in range(10):
        if expect_bytes(source, 1)[0] < 128:
            return
    raise ValueError("A comparison bundle delta offset exceeds the size limit.")


def inflate_object(source, expected_size, check_interrupted):
    """Check zlib extent and length without retaining expanded object data."""
    inflater = zlib.decompressobj()
    remaining = expected_size
    prefix = b""
    while not inflater.eof:
        check_interrupted()
        chunk = source.read(BLOCK_BYTES)
        if not chunk:
            raise ValueError("A comparison bundle has a truncated packed object.")
        while chunk and not inflater.eof:
            check_interrupted()
            data = inflater.decompress(chunk, min(BLOCK_BYTES, remaining + 1))
            remaining -= len(data)
            if remaining < 0:
                raise ValueError("A comparison bundle object exceeds its declared size.")
            if len(prefix) < 10:
                prefix += data[:10 - len(prefix)]
            chunk = inflater.unconsumed_tail
        if inflater.unused_data:
            source.seek(-len(inflater.unused_data), 1)
    if remaining:
        raise ValueError("A comparison bundle object is smaller than its declared size.")
    return prefix


def delta_output_size(prefix):
    values = []
    value = shift = 0
    for byte in prefix:
        value |= (byte & 127) << shift
        if byte < 128:
            values.append(value)
            if len(values) == 2:
                return values[1]
            value = shift = 0
        else:
            shift += 7
            if shift >= 35:
                break
    raise ValueError("A comparison bundle has an invalid delta size header.")


def inspect_bundle_pack(path, revision, check_interrupted=lambda: None):
    """Return the format and pack offset after verifying the bundle bounds."""
    try:
        with Path(path).open("rb") as source:
            version_line = source.readline(MAX_BUNDLE_HEADER_BYTES + 1)
            if version_line not in (b"# v2 git bundle\n", b"# v3 git bundle\n"):
                raise ValueError("The comparison bundle version is unsupported.")
            header_bytes = len(version_line)
            object_format = "sha1"
            format_seen = False
            while True:
                check_interrupted()
                line = source.readline(MAX_BUNDLE_HEADER_BYTES + 1 - header_bytes)
                header_bytes += len(line)
                if header_bytes > MAX_BUNDLE_HEADER_BYTES or not line.endswith(b"\n"):
                    raise ValueError("The comparison bundle header is incomplete or too large.")
                if line == b"\n":
                    break
                if line.startswith(b"@object-format="):
                    if format_seen or version_line == b"# v2 git bundle\n":
                        raise ValueError("The comparison bundle object format is ambiguous.")
                    object_format = line[len(b"@object-format="):-1].decode("ascii")
                    format_seen = True
                elif line.startswith(b"@"):
                    raise ValueError("A comparison bundle cannot declare filters or other capabilities.")
                elif line.startswith(b"-"):
                    raise ValueError("A comparison bundle must be self-contained without prerequisites.")
            if object_format not in ("sha1", "sha256"):
                raise ValueError("The comparison bundle object format is unsupported.")
            try:
                object_id_bytes = hashlib.new(object_format, usedforsecurity=False).digest_size
            except ValueError as err:
                raise ValueError("The comparison bundle object format is unsupported.") from err
            if not object_id_bytes or len(revision) != object_id_bytes * 2:
                raise ValueError("The comparison bundle object format differs from the assigned revision.")
            pack_offset = source.tell()
            signature, version, count = struct.unpack(">4sII", expect_bytes(source, 12))
            if signature != b"PACK" or version not in (2, 3) or not 0 < count <= MAX_PACK_OBJECTS:
                raise ValueError("The comparison bundle pack header or object count is unsupported.")
            expanded = 0
            for _ in range(count):
                check_interrupted()
                object_type, stored_size = object_header(source)
                if object_type not in (1, 2, 3, 4, 6, 7) or stored_size > MAX_OBJECT_BYTES:
                    raise ValueError("A comparison bundle object type or size is unsupported.")
                if object_type == 6:
                    offset_reference(source)
                elif object_type == 7:
                    expect_bytes(source, object_id_bytes)
                expanded += stored_size
                if expanded > MAX_EXPANDED_BYTES:
                    raise ValueError("The comparison bundle exceeds the expanded history limit.")
                prefix = inflate_object(source, stored_size, check_interrupted)
                if object_type in (6, 7):
                    result_size = delta_output_size(prefix)
                    expanded += result_size
                    if result_size > MAX_OBJECT_BYTES or expanded > MAX_EXPANDED_BYTES:
                        raise ValueError("The comparison bundle exceeds the expanded history limit.")
            expect_bytes(source, object_id_bytes)
            if source.read(1):
                raise ValueError("The comparison bundle has data after its pack trailer.")
            return object_format, pack_offset
    except zlib.error as err:
        raise ValueError("A comparison bundle contains invalid compressed object data.") from err
