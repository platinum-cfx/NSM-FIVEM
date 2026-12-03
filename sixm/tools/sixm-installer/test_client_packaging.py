from __future__ import annotations

import io
import os
import struct
import tempfile
import unittest
import zipfile
from pathlib import Path

import build_client_artifact as packager
import prepare_client_archive as stager


class ClientPackagingTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        self.cache = self.root / "fivereborn"
        self.cache.mkdir()
        self._write_client_cache(self.cache)

    def tearDown(self) -> None:
        self.temp.cleanup()

    @staticmethod
    def _write_client_cache(root: Path) -> None:
        (root / "citizen" / "ros").mkdir(parents=True)
        (root / "citizen" / "ui.zip").parent.mkdir(parents=True, exist_ok=True)
        ui = io.BytesIO()
        with zipfile.ZipFile(ui, "w", compression=zipfile.ZIP_DEFLATED) as archive:
            archive.writestr("root.html", "<html>SIXM fixture</html>")
        (root / "CitizenFX.exe").write_bytes(b"MZ" + "SIXM".encode("utf-16le") + b"\x00" * 8)
        (root / "CoreRT.dll").write_bytes(b"MZ" + b"runtime fixture")
        (root / "legitimacy.dll").write_bytes(b"MZ" + b"legitimacy fixture")
        (root / "citizen" / "ros" / "ros.crt").write_bytes(b"fixture certificate")
        (root / "citizen" / "ros" / "ros.key").write_bytes(b"fixture private signing key")
        (root / "citizen" / "ui.zip").write_bytes(ui.getvalue())
        (root / "SIXM-Masterlist.exe").write_bytes(b"local testing artifact")
        (root / "ticket-signing-key.pem").write_text("must not ship", encoding="utf-8")
        (root / "logs" / "client.log").parent.mkdir(parents=True, exist_ok=True)
        (root / "logs" / "client.log").write_text("local log", encoding="utf-8")

    def _stage(self, output: Path) -> None:
        count = stager.stage_client_cache(self.cache, output)
        self.assertGreaterEqual(count, 5)

    @staticmethod
    def _copy_zip_with_extra_member(source_path: Path, output_path: Path, name: str, content: bytes) -> None:
        with zipfile.ZipFile(source_path, "r") as source, zipfile.ZipFile(output_path, "w") as output:
            for info in source.infolist():
                output.writestr(info.filename, source.read(info.filename))
            output.writestr(name, content)

    def test_stage_renames_bootstrap_exe_and_excludes_local_artifacts(self) -> None:
        staged = self.root / "staged.zip"
        self._stage(staged)
        with zipfile.ZipFile(staged) as archive:
            names = set(archive.namelist())
            self.assertIn("SIXM-Client/SIXM.exe", names)
            self.assertNotIn("SIXM-Client/CitizenFX.exe", names)
            self.assertNotIn("SIXM-Client/SIXM-Masterlist.exe", names)
            self.assertNotIn("SIXM-Client/citizen/ros/ros.key", names)
            self.assertNotIn("SIXM-Client/ticket-signing-key.pem", names)
            self.assertNotIn("SIXM-Client/logs/client.log", names)
            self.assertEqual(archive.read("SIXM-Client/SIXM.exe"), b"MZ" + "SIXM".encode("utf-16le") + b"\x00" * 8)
            self.assertIsNone(archive.testzip())

    def test_stagers_reject_unicode_control_characters_in_paths(self) -> None:
        with self.assertRaisesRegex(ValueError, "unsafe client-cache path"):
            stager.safe_member_name(Path("fixture\u0085.txt"))
        with self.assertRaisesRegex(packager.PackageError, "unsafe ZIP member name"):
            packager.safe_member_name("SIXM-Client/fixture\u0085.txt")

    def test_stage_rejects_symlinked_directories(self) -> None:
        outside = self.root / "outside"
        outside.mkdir()
        link = self.cache / "linked-folder"
        try:
            link.symlink_to(outside, target_is_directory=True)
        except (OSError, NotImplementedError):
            self.skipTest("symlink creation is unavailable on this host")
        with self.assertRaisesRegex(ValueError, "must not contain symlinks"):
            stager.stage_client_cache(self.cache, self.root / "bad.zip")

    def test_stage_rejects_output_inside_cache(self) -> None:
        with self.assertRaisesRegex(ValueError, "outside the client cache root"):
            stager.stage_client_cache(self.cache, self.cache / "nested.zip")

    def test_package_and_sfx_are_reproducible_and_preserve_client_bytes(self) -> None:
        staged = self.root / "staged.zip"
        self._stage(staged)
        bootstrapper = self.root / "bootstrapper.exe"
        bootstrapper.write_bytes(b"MZ" + bytes(range(1, 128)))

        zip_a = self.root / "one" / "SIXM-client.zip"
        exe_a = self.root / "one" / "SIXM.exe"
        zip_b = self.root / "two" / "SIXM-client.zip"
        exe_b = self.root / "two" / "SIXM.exe"
        hash_a = packager.write_reproducible_client_zip(staged, zip_a)
        hash_b = packager.write_reproducible_client_zip(staged, zip_b)
        self.assertEqual(zip_a.read_bytes(), zip_b.read_bytes())
        self.assertEqual(hash_a, hash_b)

        original_client_exe = b"MZ" + "SIXM".encode("utf-16le") + b"\x00" * 8
        packager.write_sfx_installer(bootstrapper, zip_a, exe_a, "sixm-0.8.0")
        packager.write_sfx_installer(bootstrapper, zip_b, exe_b, "sixm-0.8.0")
        self.assertEqual(exe_a.read_bytes(), exe_b.read_bytes())

        installer = exe_a.read_bytes()
        self.assertTrue(installer.startswith(bootstrapper.read_bytes()))
        offset, size, build_id, magic = struct.unpack(packager.TRAILER_FORMAT, installer[-packager.TRAILER_SIZE :])
        self.assertEqual(offset, bootstrapper.stat().st_size)
        self.assertEqual(size, zip_a.stat().st_size)
        self.assertIn(b"sixm-0.8.0-", build_id)
        self.assertEqual(magic, packager.TRAILER_MAGIC)
        with zipfile.ZipFile(io.BytesIO(installer[offset : offset + size])) as embedded:
            self.assertIsNone(embedded.testzip())
            self.assertEqual(embedded.read("SIXM-Client/SIXM.exe"), original_client_exe)
            self.assertNotIn("SIXM-Client/citizen/ros/ros.key", embedded.namelist())

    def test_package_rejects_path_traversal(self) -> None:
        staged = self.root / "unsafe.zip"
        with zipfile.ZipFile(staged, "w", compression=zipfile.ZIP_DEFLATED) as archive:
            archive.writestr("SIXM-Client/SIXM.exe", b"MZclient")
            archive.writestr("SIXM-Client/CoreRT.dll", b"MZruntime")
            archive.writestr("SIXM-Client/legitimacy.dll", b"MZlegitimacy")
            archive.writestr("SIXM-Client/citizen/ros/ros.crt", b"cert")
            nested_ui = io.BytesIO()
            with zipfile.ZipFile(nested_ui, "w") as ui:
                ui.writestr("root.html", "fixture")
            archive.writestr("SIXM-Client/citizen/ui.zip", nested_ui.getvalue())
            archive.writestr("SIXM-Client/../outside.exe", b"MZunsafe")
        with self.assertRaisesRegex(packager.PackageError, "unsafe ZIP member"):
            packager.write_reproducible_client_zip(staged, self.root / "output.zip")

    def test_package_rejects_ros_private_signing_key(self) -> None:
        staged = self.root / "staged.zip"
        self._stage(staged)
        unsafe = self.root / "staged-with-ros-key.zip"
        self._copy_zip_with_extra_member(
            staged,
            unsafe,
            "SIXM-Client/citizen/ros/ros.key",
            b"fixture private signing key",
        )
        with self.assertRaisesRegex(packager.PackageError, "private signing key"):
            packager.write_reproducible_client_zip(unsafe, self.root / "output.zip")

    def test_package_rejects_file_directory_collisions(self) -> None:
        staged = self.root / "staged.zip"
        self._stage(staged)
        unsafe = self.root / "file-directory-collision.zip"
        self._copy_zip_with_extra_member(staged, unsafe, "SIXM-Client/citizen", b"not a directory")
        with self.assertRaisesRegex(packager.PackageError, "file/directory collision"):
            packager.write_reproducible_client_zip(unsafe, self.root / "output.zip")

    def test_package_rejects_nsm_product_artifacts_by_extension(self) -> None:
        staged = self.root / "staged.zip"
        self._stage(staged)
        for index, name in enumerate((
            "SIXM-Client/NSM.exe",
            "SIXM-Client/tools/NSM-debug.ZIP",
            "SIXM-Client/NSM-installer.msi",
        )):
            with self.subTest(name=name):
                unsafe = self.root / f"staged-with-nsm-{index}.zip"
                self._copy_zip_with_extra_member(staged, unsafe, name, b"MZ non-SIXM fixture")
                with self.assertRaisesRegex(packager.PackageError, "non-SIXM product artifact"):
                    packager.write_reproducible_client_zip(unsafe, self.root / "output.zip")

    def test_package_rejects_a_masterlist_executable_from_the_client_runtime(self) -> None:
        staged = self.root / "staged.zip"
        self._stage(staged)
        unsafe = self.root / "staged-with-masterlist.zip"
        self._copy_zip_with_extra_member(
            staged,
            unsafe,
            "SIXM-Client/SIXM-Masterlist.exe",
            b"MZ not a client runtime file",
        )
        with self.assertRaisesRegex(packager.PackageError, "non-SIXM product artifact"):
            packager.write_reproducible_client_zip(unsafe, self.root / "output.zip")

    def test_package_rejects_sixm_server_artifacts(self) -> None:
        staged = self.root / "staged.zip"
        self._stage(staged)
        for index, name in enumerate(("SIXM-Client/SIXM-Server.zip", "SIXM-Client/sixm-server.exe")):
            with self.subTest(name=name):
                unsafe = self.root / f"staged-with-server-{index}.zip"
                self._copy_zip_with_extra_member(staged, unsafe, name, b"other SIXM product artifact")
                with self.assertRaisesRegex(packager.PackageError, "non-SIXM product artifact"):
                    packager.write_reproducible_client_zip(unsafe, self.root / "output.zip")


if __name__ == "__main__":
    unittest.main()
