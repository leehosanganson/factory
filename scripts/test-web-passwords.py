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
            passwords.compose_local.write_private(path, b"private test data")
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            with self.assertRaises(FileExistsError):
                passwords.compose_local.write_private(path, b"replacement")
            self.assertEqual(path.read_bytes(), b"private test data")

    def test_compose_password_mode(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "config"
            previous = os.environ.get("FACTORY_COMPOSE_PASSWORD_LOGIN")
            try:
                os.environ["FACTORY_COMPOSE_PASSWORD_LOGIN"] = "1"
                passwords.compose_local.create(path)
            finally:
                if previous is None:
                    os.environ.pop("FACTORY_COMPOSE_PASSWORD_LOGIN", None)
                else:
                    os.environ["FACTORY_COMPOSE_PASSWORD_LOGIN"] = previous
            config = json.loads((path / "server.json").read_text())
            self.assertEqual(config["web_ui"]["password_file"], "/etc/factory/web-passwords.json")
            credentials = json.loads((path / "web-credentials.json").read_text())
            accounts = json.loads((path / "web-passwords.json").read_text())["accounts"]
            self.assertEqual({a["username"] for a in accounts}, {"owner", "operator"})
            for a in accounts:
                derived = hashlib.pbkdf2_hmac("sha256", credentials[a["username"]].encode(), bytes.fromhex(a["salt"]), 600000).hex()
                self.assertEqual(derived, a["password_hash"])
            for file in path.iterdir():
                self.assertEqual(file.stat().st_mode & 0o777, 0o600)
            self.assertNotIn("web_ui", json.loads((path / "worker.json").read_text()))


if __name__ == "__main__":
    unittest.main()
