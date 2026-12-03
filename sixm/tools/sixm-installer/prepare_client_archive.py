#!/usr/bin/env python3
"""Stage a SIXM client cache into a safe, portable ZIP for the installer packager."""
from __future__ import annotations

import argparse
import io
import os
import stat
import tempfile
import unicodedata
import zipfile
from pathlib import Path

ARCHIVE_PREFIX = "SIXM-Client/"
REQUIRED_MEMBERS = {
    "SIXM-Client/SIXM.exe",
    "SIXM-Client/CoreRT.dll",
    "SIXM-Client/citizen/ros/ros.crt",
    "SIXM-Client/legitimacy.dll",
    "SIXM-Client/citizen/ui.zip",
}
EXCLUDED_TOP_LEVEL_DIRS = {
    ".build-cache",
    ".git",
    "data/cache",
    "local-first-logs",
    "logs",
    "mirror-cache",
    "repair-info",
}
EXCLUDED_RELATIVE_PATHS = {
    "citizen/ros/ros.key",
}
EXCLUDED_FILES = {
    "diagnostic-notes.txt",
    "forum.json",
    "keymaster.json",
    "readme-localtest.txt",
    "sha256sums.txt",
    "sixm-masterlist.exe",
    "start-local-first.bat",
    "start-local-first.ps1",
    "start-localhost.bat",
    "start-localhost.ps1",
    "state.json",
    "ticket-signing-key.pem",
    "version.json",
}


def safe_member_name(relative: Path) -> str:
    """Return a normalized ZIP member path, rejecting names unsafe on Windows."""
    member = relative.as_posix()
    parts = member.split("/")
    if (
        not member
        or member.startswith("/")
        or "\\" in member
        or ":" in member
        or any(part in ("", ".", "..") for part in parts)
        or any(part.endswith((".", " ")) for part in parts)
        or any(any(unicodedata.category(char) == "Cc" or char in '<>"|?*' for char in part) for part in parts)
    ):
        raise ValueError(f"unsafe client-cache path: {relative}")
    return ARCHIVE_PREFIX + member


def should_exclude(relative: Path) -> bool:
    parts = relative.parts
    if not parts:
        return True
    lowered = tuple(part.lower() for part in parts)
    if lowered[0] in EXCLUDED_TOP_LEVEL_DIRS:
        return True
    if "/".join(lowered) in EXCLUDED_RELATIVE_PATHS:
        return True
    if len(lowered) >= 2 and "/".join(lowered[:2]) == "data/cache":
        return True
    return lowered[-1] in EXCLUDED_FILES


def stage_client_cache(client_root: Path, output: Path) -> int:
    source_root = client_root.resolve(strict=True)
    output.parent.mkdir(parents=True, exist_ok=True)
    output = output.parent.resolve() / output.name
    if output.is_symlink():
        raise ValueError(f"output must not be a symlink: {output}")
    try:
        output.relative_to(source_root)
    except ValueError:
        pass
    else:
        raise ValueError("output archive must be outside the client cache root")

    members: set[str] = set()
    folded_members: set[str] = set()
    exe_found = False
    fd, temporary_name = tempfile.mkstemp(prefix=f".{output.name}.", suffix=".tmp", dir=output.parent)
    os.close(fd)
    temporary = Path(temporary_name)

    try:
        with zipfile.ZipFile(temporary, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=1) as archive:
            for path in sorted(source_root.rglob("*")):
                if path.is_symlink():
                    raise ValueError(f"client cache must not contain symlinks: {path}")
                file_stat = path.lstat()
                if stat.S_ISDIR(file_stat.st_mode):
                    continue
                if not stat.S_ISREG(file_stat.st_mode):
                    raise ValueError(f"client cache contains a non-regular file: {path}")

                resolved = path.resolve(strict=True)
                if not resolved.is_relative_to(source_root):
                    raise ValueError(f"client cache path escapes its root: {path}")
                relative = path.relative_to(source_root)
                member_relative = relative.as_posix()
                if should_exclude(relative):
                    continue
                if member_relative == "CitizenFX.exe":
                    member_relative = "SIXM.exe"
                    exe_found = True
                elif member_relative == "SIXM.exe":
                    exe_found = True

                member = safe_member_name(Path(member_relative))
                folded = member.casefold()
                if member in members or folded in folded_members:
                    raise ValueError(f"duplicate staged archive member (Windows case-insensitive): {member}")
                members.add(member)
                folded_members.add(folded)
                archive.write(path, member)

        missing = sorted(REQUIRED_MEMBERS - members)
        if not exe_found or missing:
            raise ValueError(
                "SIXM client cache is incomplete; "
                + ("SIXM.exe/CitizenFX.exe is missing. " if not exe_found else "")
                + (f"Missing required files: {', '.join(missing)}" if missing else "")
            )

        with zipfile.ZipFile(temporary, "r") as archive:
            broken = archive.testzip()
            if broken:
                raise ValueError(f"staged SIXM client archive failed CRC validation at {broken}")
            with archive.open("SIXM-Client/citizen/ui.zip") as ui_file:
                ui_bytes = ui_file.read()
            with zipfile.ZipFile(io.BytesIO(ui_bytes), "r") as ui_archive:
                ui_broken = ui_archive.testzip()
                if ui_broken:
                    raise ValueError(f"client UI archive failed CRC validation at {ui_broken}")

        os.replace(temporary, output)
        return len(members)
    except Exception:
        temporary.unlink(missing_ok=True)
        raise


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--client-root", type=Path, required=True, help="Cfx output cache directory (caches/fivereborn)")
    parser.add_argument("--output", type=Path, required=True, help="Staged SIXM-Client input ZIP")
    args = parser.parse_args()

    count = stage_client_cache(args.client_root, args.output)
    output = args.output.parent.resolve() / args.output.name
    print(f"Staged {count} files ({output.stat().st_size} bytes) from {args.client_root.resolve()}")


if __name__ == "__main__":
    main()
