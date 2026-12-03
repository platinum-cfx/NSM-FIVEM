#!/usr/bin/env python3
"""Create a reproducible SIXM ZIP and self-extracting installer from a staged client.

This is a packaging-only step: it never rewrites executable, DLL, authentication, or UI
contents. Brand and runtime changes must be made in the SIXM source/build inputs and
reviewed there, not applied as opaque post-build binary patches.
"""
from __future__ import annotations

import argparse
import hashlib
import os
import re
import shutil
import stat
import struct
import tempfile
import unicodedata
import zipfile
from pathlib import Path
from typing import BinaryIO

ARCHIVE_PREFIX = "SIXM-Client/"
TRAILER_MAGIC = b"SIXMSFX01"
TRAILER_SIZE = 48
TRAILER_FORMAT = "<QQ23s9s"
FIXED_ZIP_TIME = (1980, 1, 1, 0, 0, 0)
REQUIRED_MEMBERS = {
    "SIXM-Client/SIXM.exe",
    "SIXM-Client/CoreRT.dll",
    "SIXM-Client/citizen/ros/ros.crt",
    "SIXM-Client/legitimacy.dll",
    "SIXM-Client/citizen/ui.zip",
}
FORBIDDEN_ARTIFACT_PATHS = {
    "sixm-client/citizen/ros/ros.key",
}
FORBIDDEN_ARTIFACT_NAMES = {
    "sixm-masterlist.exe",
    "sixm-server.exe",
    "sixm-server.zip",
    "nsm-client.exe",
    "nsm-masterlist.exe",
    "nsm-server.exe",
    "nsm-server.zip",
}


class PackageError(ValueError):
    """Raised when the input archive is incomplete or unsafe to install."""


def safe_member_name(name: str, is_dir: bool = False) -> str:
    """Validate an archive path for both ZIP semantics and Windows extraction."""
    if is_dir and name.endswith("/"):
        name = name[:-1]
    if is_dir and name == ARCHIVE_PREFIX.rstrip("/"):
        return ARCHIVE_PREFIX
    if (
        not name
        or name.startswith("/")
        or "\\" in name
        or ":" in name
        or any(unicodedata.category(char) == "Cc" or char in '<>"|?*' for char in name)
    ):
        raise PackageError(f"unsafe ZIP member name: {name!r}")
    parts = name.split("/")
    if any(part in ("", ".", "..") or part.endswith((".", " ")) for part in parts):
        raise PackageError(f"unsafe ZIP member path: {name!r}")
    if not name.startswith(ARCHIVE_PREFIX):
        raise PackageError(f"ZIP member is outside {ARCHIVE_PREFIX!r}: {name!r}")
    relative = name[len(ARCHIVE_PREFIX) :]
    if not relative:
        if is_dir:
            return name + "/"
        raise PackageError("the client archive root is not a file")
    if any(part.upper().split(".", 1)[0] in {"CON", "PRN", "AUX", "NUL", *(f"COM{i}" for i in range(1, 10)), *(f"LPT{i}" for i in range(1, 10))} for part in parts):
        raise PackageError(f"Windows-reserved ZIP path: {name!r}")
    return name + ("/" if is_dir else "")


def zip_member_is_symlink(info: zipfile.ZipInfo) -> bool:
    mode = info.external_attr >> 16
    return stat.S_ISLNK(mode)


def stream_contains(stream: BinaryIO, needle: bytes) -> bool:
    overlap = b""
    while block := stream.read(1024 * 1024):
        data = overlap + block
        if needle in data:
            return True
        overlap = data[-max(0, len(needle) - 1) :] if len(needle) > 1 else b""
    return False


def verify_input_archive(source: zipfile.ZipFile) -> dict[str, zipfile.ZipInfo]:
    if source.testzip() is not None:
        raise PackageError("input client ZIP failed CRC validation")

    files: dict[str, zipfile.ZipInfo] = {}
    folded: set[str] = set()
    nodes: dict[str, bool] = {}
    for info in source.infolist():
        is_dir = info.is_dir()
        name = safe_member_name(info.filename, is_dir)
        if zip_member_is_symlink(info):
            raise PackageError(f"client ZIP contains a symbolic link: {info.filename}")
        mode = info.external_attr >> 16
        file_type = stat.S_IFMT(mode)
        if file_type and file_type not in (stat.S_IFREG, stat.S_IFDIR):
            raise PackageError(f"client ZIP contains a non-regular file: {info.filename}")
        normalized_name = name[:-1] if is_dir and name.endswith("/") else name
        relative = normalized_name[len(ARCHIVE_PREFIX) :]
        if not relative:
            if is_dir:
                continue
            raise PackageError("the client archive root is not a file")

        normalized = normalized_name.casefold()
        if normalized in folded:
            raise PackageError(f"client ZIP has duplicate case-insensitive paths: {name}")
        folded.add(normalized)
        parts = relative.split("/")
        for index in range(1, len(parts)):
            parent = (ARCHIVE_PREFIX + "/".join(parts[:index])).casefold()
            if nodes.get(parent) is False:
                raise PackageError(f"client ZIP file is also used as a directory: {name}")
            nodes.setdefault(parent, True)

        if is_dir:
            if nodes.get(normalized) is False:
                raise PackageError(f"client ZIP file/directory collision: {name}")
            nodes[normalized] = True
            continue
        if nodes.get(normalized) is True:
            raise PackageError(f"client ZIP file/directory collision: {name}")
        nodes[normalized] = False
        files[name] = info
        if normalized in FORBIDDEN_ARTIFACT_PATHS:
            raise PackageError(f"client ZIP contains a private signing key: {name}")
        basename = Path(name).name.casefold()
        if basename in FORBIDDEN_ARTIFACT_NAMES or (
            basename.startswith("nsm") and Path(basename).suffix in {".exe", ".zip", ".msi"}
        ):
            raise PackageError(f"client ZIP contains a non-SIXM product artifact: {name}")

    missing = sorted(REQUIRED_MEMBERS - files.keys())
    if missing:
        raise PackageError("client ZIP is incomplete; missing: " + ", ".join(missing))

    for member in (
        "SIXM-Client/SIXM.exe",
        "SIXM-Client/CoreRT.dll",
        "SIXM-Client/legitimacy.dll",
    ):
        with source.open(files[member], "r") as executable:
            if executable.read(2) != b"MZ":
                raise PackageError(f"expected a Windows PE binary at {member}")

    with source.open(files["SIXM-Client/SIXM.exe"], "r") as launcher:
        if not stream_contains(launcher, "SIXM".encode("utf-16le")):
            raise PackageError("SIXM.exe does not contain the SIXM product name; refusing a mislabelled client build")

    with source.open(files["SIXM-Client/citizen/ui.zip"], "r") as ui_file:
        with zipfile.ZipFile(ui_file, "r") as ui_archive:
            if ui_archive.testzip() is not None:
                raise PackageError("nested SIXM client UI ZIP failed CRC validation")
    return files


def _copy_file(source: BinaryIO, destination: BinaryIO) -> None:
    shutil.copyfileobj(source, destination, length=1024 * 1024)


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def write_reproducible_client_zip(input_zip: Path, output_zip: Path) -> str:
    output_zip.parent.mkdir(parents=True, exist_ok=True)
    output_zip = output_zip.parent.resolve() / output_zip.name
    if output_zip.is_symlink():
        raise PackageError(f"output ZIP must not be a symlink: {output_zip}")
    if input_zip.resolve() == output_zip:
        raise PackageError("input and output ZIP paths must be different")

    fd, temporary_name = tempfile.mkstemp(prefix=f".{output_zip.name}.", suffix=".tmp", dir=output_zip.parent)
    os.close(fd)
    temporary = Path(temporary_name)
    try:
        with zipfile.ZipFile(input_zip, "r") as source:
            files = verify_input_archive(source)
            with zipfile.ZipFile(temporary, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6, allowZip64=True) as output:
                for name in sorted(files):
                    source_info = files[name]
                    info = zipfile.ZipInfo(name, date_time=FIXED_ZIP_TIME)
                    info.compress_type = zipfile.ZIP_DEFLATED
                    info.create_system = 3
                    source_mode = source_info.external_attr >> 16
                    permissions = stat.S_IMODE(source_mode) if source_mode else 0o644
                    if not permissions:
                        permissions = 0o644
                    info.external_attr = (stat.S_IFREG | permissions) << 16
                    info.file_size = source_info.file_size
                    with source.open(source_info, "r") as in_file, output.open(info, "w", force_zip64=True) as out_file:
                        _copy_file(in_file, out_file)

        with zipfile.ZipFile(temporary, "r") as check:
            if check.testzip() is not None:
                raise PackageError("reproducible client ZIP failed CRC validation")
        os.replace(temporary, output_zip)
        return sha256_file(output_zip)
    except Exception:
        temporary.unlink(missing_ok=True)
        raise


class FileSlice:
    """Seekable bounded view over a section of an open file, used for SFX verification."""

    def __init__(self, stream: BinaryIO, start: int, length: int) -> None:
        self.stream = stream
        self.start = start
        self.length = length
        self.position = 0

    def seekable(self) -> bool:
        return True

    def readable(self) -> bool:
        return True

    def tell(self) -> int:
        return self.position

    def seek(self, offset: int, whence: int = os.SEEK_SET) -> int:
        if whence == os.SEEK_SET:
            position = offset
        elif whence == os.SEEK_CUR:
            position = self.position + offset
        elif whence == os.SEEK_END:
            position = self.length + offset
        else:
            raise ValueError(f"invalid seek mode: {whence}")
        if position < 0:
            raise ValueError("seek before embedded ZIP start")
        self.position = min(position, self.length)
        return self.position

    def read(self, size: int = -1) -> bytes:
        if self.position >= self.length:
            return b""
        if size < 0:
            size = self.length - self.position
        size = min(size, self.length - self.position)
        self.stream.seek(self.start + self.position)
        data = self.stream.read(size)
        self.position += len(data)
        return data


def write_sfx_installer(bootstrapper: Path, client_zip: Path, output_exe: Path, build_id_prefix: str) -> str:
    if not re.fullmatch(r"[A-Za-z0-9._-]{1,10}", build_id_prefix):
        raise PackageError("build ID prefix must be 1-10 ASCII letters, digits, dots, underscores, or hyphens")
    bootstrapper = bootstrapper.resolve(strict=True)
    with bootstrapper.open("rb") as stream:
        if stream.read(2) != b"MZ":
            raise PackageError("bootstrapper is not a Windows executable")

    output_exe.parent.mkdir(parents=True, exist_ok=True)
    output_exe = output_exe.parent.resolve() / output_exe.name
    if output_exe.is_symlink():
        raise PackageError(f"output installer must not be a symlink: {output_exe}")
    if output_exe.resolve() in {bootstrapper, client_zip.resolve()}:
        raise PackageError("installer output must not overwrite an input file")

    zip_size = client_zip.stat().st_size
    if zip_size <= 0:
        raise PackageError("client ZIP is empty")
    digest = hashlib.sha256()
    with client_zip.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    payload_hash = digest.hexdigest()
    sfx_build_id = f"{build_id_prefix}-{payload_hash[:12]}".encode("ascii")
    if len(sfx_build_id) > 23:
        raise PackageError("SFX build ID exceeds the 23-byte trailer field")
    sfx_build_id = sfx_build_id.ljust(23, b"\x00")

    bootstrapper_size = bootstrapper.stat().st_size
    trailer = struct.pack(TRAILER_FORMAT, bootstrapper_size, zip_size, sfx_build_id, TRAILER_MAGIC)
    fd, temporary_name = tempfile.mkstemp(prefix=f".{output_exe.name}.", suffix=".tmp", dir=output_exe.parent)
    os.close(fd)
    temporary = Path(temporary_name)
    try:
        with bootstrapper.open("rb") as stub, client_zip.open("rb") as payload, temporary.open("wb") as output:
            shutil.copyfileobj(stub, output, length=1024 * 1024)
            shutil.copyfileobj(payload, output, length=1024 * 1024)
            output.write(trailer)

        with temporary.open("rb") as installer:
            if installer.read(2) != b"MZ":
                raise PackageError("assembled installer is not a Windows executable")
            installer.seek(-TRAILER_SIZE, os.SEEK_END)
            trailer_data = installer.read(TRAILER_SIZE)
            payload_offset, payload_size, build_id, magic = struct.unpack(TRAILER_FORMAT, trailer_data)
            if magic != TRAILER_MAGIC or payload_offset != bootstrapper_size or payload_size != zip_size:
                raise PackageError("assembled installer trailer did not validate")
            with zipfile.ZipFile(FileSlice(installer, payload_offset, payload_size), "r") as embedded:
                if embedded.testzip() is not None:
                    raise PackageError("embedded SIXM client ZIP failed CRC validation")
                if not REQUIRED_MEMBERS.issubset(set(embedded.namelist())):
                    raise PackageError("embedded installer is missing required SIXM client files")

        os.replace(temporary, output_exe)
        return sha256_file(output_exe)
    except Exception:
        temporary.unlink(missing_ok=True)
        raise


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-zip", type=Path, required=True, help="ZIP produced by prepare_client_archive.py")
    parser.add_argument("--bootstrapper", type=Path, required=True, help="Windows SIXM installer bootstrapper")
    parser.add_argument("--output-zip", type=Path, required=True, help="Reproducible branded SIXM client ZIP")
    parser.add_argument("--output-exe", type=Path, required=True, help="Single-file SIXM.exe installer")
    parser.add_argument("--build-id", default="sixm-0.8.0", help="Short SFX build ID prefix (max 10 ASCII characters)")
    args = parser.parse_args()

    zip_hash = write_reproducible_client_zip(args.base_zip, args.output_zip)
    installer_hash = write_sfx_installer(args.bootstrapper, args.output_zip, args.output_exe, args.build_id)
    print(f"SHA256 {zip_hash}  {args.output_zip}")
    print(f"SHA256 {installer_hash}  {args.output_exe}")


if __name__ == "__main__":
    main()
