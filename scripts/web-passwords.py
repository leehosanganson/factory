#!/usr/bin/env python3
"""Create a private Factory web password verifier without replacing any file."""

import argparse
import getpass
import hashlib
import json
import os
import re
import secrets
import warnings
from pathlib import Path


def write_private(path, content):
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
    descriptor = os.open(path, flags, 0o600)
    try:
        with os.fdopen(descriptor, "wb") as stream:
            stream.write(content)
            stream.flush()
            os.fchmod(stream.fileno(), 0o600)
            os.fsync(stream.fileno())
    except BaseException:
        path.unlink()
        raise


def account(username, principal_id, password):
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}", username):
        raise ValueError("username must contain 1-64 letters, digits, underscores or hyphens")
    if not 12 <= len(password.encode()) <= 1024:
        raise ValueError("password must contain 12-1024 UTF-8 bytes")
    salt = secrets.token_bytes(16)
    return {"username": username, "principal_id": principal_id, "salt": salt.hex(),
            "password_hash": hashlib.pbkdf2_hmac("sha256", password.encode(), salt, 600000).hex()}


def hidden_password(prompt):
    with warnings.catch_warnings():
        warnings.simplefilter("error", getpass.GetPassWarning)
        return getpass.getpass(prompt)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="new verifier file in a private directory")
    parser.add_argument("--account", action="append", required=True, metavar="USERNAME=PRINCIPAL_ID")
    args = parser.parse_args()
    try:
        records = []
        names = set()
        for mapping in args.account:
            username, principal = mapping.split("=", 1)
            if username in names or not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}", principal):
                raise ValueError("duplicate username or invalid principal")
            names.add(username)
            password = hidden_password(f"Password for {username}: ")
            if password != hidden_password("Confirm password: "):
                raise ValueError("passwords differ")
            records.append(account(username, principal, password))
        write_private(args.output, (json.dumps({"version": 1, "accounts": records}, indent=2) + "\n").encode())
    except (OSError, ValueError, EOFError, getpass.GetPassWarning):
        parser.exit(1, "Could not create verifier: check account names, matching passwords, and a new writable output path.\n")
    print("Created private web password verifier. Configure web_ui.password_file and restart the server.")


if __name__ == "__main__":
    main()
