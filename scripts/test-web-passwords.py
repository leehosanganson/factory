#!/usr/bin/env python3
"""Verify web password provisioning without reading any operator credentials."""

import hashlib
import importlib.util
import json
import os
from pathlib import Path
import tempfile
import unittest
import warnings
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("web_passwords", Path(__file__).with_name("web-passwords.py"))
passwords = importlib.util.module_from_spec(spec)
spec.loader.exec_module(passwords)


class PasswordProvisioning(unittest.TestCase):
    def test_hidden_input_unavailable_fails_before_fallback_read(self):
        def unavailable(prompt):
            warnings.warn("cannot hide input", passwords.getpass.GetPassWarning)
            self.fail("visible input fallback was reached")
        with patch.object(passwords.getpass, "getpass", side_effect=unavailable):
            with self.assertRaises(passwords.getpass.GetPassWarning):
                passwords.hidden_password("Password: ")

    def test_private_file_remains_readable_with_restrictive_umask(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "verifier.json"
            previous = os.umask(0o777)
            try:
                passwords.write_private(path, b"private test data")
            finally:
                os.umask(previous)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertEqual(path.read_bytes(), b"private test data")

    def test_write_failure_removes_partial_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "verifier.json"
            with patch.object(passwords.os, "fsync", side_effect=OSError("write failed")):
                with self.assertRaises(OSError):
                    passwords.write_private(path, b"partial data")
            self.assertFalse(path.exists())

    def test_symlink_target_is_not_replaced(self):
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / "existing.json"
            target.write_bytes(b"original data")
            path = Path(tmp) / "verifier.json"
            path.symlink_to(target)
            with self.assertRaises(FileExistsError):
                passwords.write_private(path, b"replacement")
            self.assertTrue(path.is_symlink())
            self.assertEqual(target.read_bytes(), b"original data")

    def test_multi_account_command(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "verifier.json"
            argv = ["web-passwords.py", str(path), "--account", "owner=local-owner",
                    "--account", "operator=local-operator"]
            with patch("sys.argv", argv), patch.object(passwords, "hidden_password", return_value="a test password only"):
                passwords.main()
            verifier = json.loads(path.read_text())
            self.assertEqual(verifier["version"], 1)
            self.assertEqual([(a["username"], a["principal_id"]) for a in verifier["accounts"]],
                             [("owner", "local-owner"), ("operator", "local-operator")])
            for record in verifier["accounts"]:
                derived = hashlib.pbkdf2_hmac("sha256", b"a test password only", bytes.fromhex(record["salt"]), 600000).hex()
                self.assertEqual(record["password_hash"], derived)

    def test_password_must_be_sixteen_bytes(self):
        with self.assertRaises(ValueError):
            passwords.account("owner", "local-owner", "fifteen bytes!!")
        passwords.account("owner", "local-owner", "sixteen bytes!!!")

    def test_verifier_and_private_non_overwrite(self):
        password = "a test password only"
        record = passwords.account("owner", "local-owner", password)
        self.assertEqual(hashlib.pbkdf2_hmac("sha256", password.encode(), bytes.fromhex(record["salt"]), 600000).hex(), record["password_hash"])
        self.assertNotEqual(record["salt"], passwords.account("owner", "local-owner", password)["salt"])
        for username, value in (("bad.name", password), ("owner", "short"), ("owner", "a" * 1025)):
            with self.assertRaises(ValueError):
                passwords.account(username, "local-owner", value)
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "verifier.json"
            passwords.write_private(path, b"private test data")
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            with self.assertRaises(FileExistsError):
                passwords.write_private(path, b"replacement")
            self.assertEqual(path.read_bytes(), b"private test data")



if __name__ == "__main__":
    unittest.main()
