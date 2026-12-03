#!/usr/bin/env python3
"""Create private, non-overwriting inputs for the local Compose control plane."""

import hashlib
import json
import os
from pathlib import Path
import secrets
import stat
import sys


def write_private(path: Path, content: bytes) -> None:
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL
    if hasattr(os, "O_NOFOLLOW"):
        flags |= os.O_NOFOLLOW
    descriptor = os.open(path, flags, 0o600)
    try:
        with os.fdopen(descriptor, "wb") as stream:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
    except BaseException:
        try:
            path.unlink()
        except FileNotFoundError:
            pass
        raise
    os.chmod(path, 0o600, follow_symlinks=False)


def limits():
    return {
        "request_body_bytes": 524288,
        "task_bytes": 262144,
        "queue_capacity": 32,
        "workers": 2,
        "max_records": 1000,
        "max_events_per_job": 200,
        "registry_bytes": 268435456,
        "job_timeout": "30m0s",
        "harness_output_bytes": 1048576,
    }


def worker_config(server):
    persistence = server.get("persistence")
    if not isinstance(persistence, dict) or persistence.get("backend") != "postgres" or not isinstance(persistence.get("dsn"), str):
        raise ValueError("server configuration must contain PostgreSQL persistence")
    return {
        "mode": "local_process",
        "execution": {"mode": "local"},
        "repositories": server["repositories"],
        "harness": {
            "executable": "/opt/factory/harness",
            "args": ["-p", "--no-session", "--append-system-prompt", "{system_prompt}", "{task}"],
        },
        "verification_checks": [["test", "-f", "compose-worker-result.txt"]],
        "persistence": persistence,
        "worker_id": "compose-local-worker",
        "limits": server.get("limits", limits()),
    }


def remote_worker_config(server):
    return {
        "controller_base_url": "http://api:8080",
        "allow_insecure_http": True,
        "shared_secret_file": "/run/factory-secrets/remote-worker-secret",
        "worker_id": "compose-remote-worker",
        "max_concurrent_jobs": limits()["workers"],
        "repositories": server["repositories"],
        "harness_profiles": {
            "compose": {
                "executable": "/usr/local/bin/pi",
                "adapter": "pi",
                "repositories": sorted(server["repositories"]),
            },
        },
        "limits": {
            "job_timeout": server.get("limits", limits())["job_timeout"],
            "harness_output_bytes": server.get("limits", limits())["harness_output_bytes"],
        },
    }


def add_worker_config(directory: Path) -> None:
    info = directory.lstat()
    if not stat.S_ISDIR(info.st_mode) or stat.S_ISLNK(info.st_mode) or info.st_uid != os.geteuid() or info.st_mode & 0o077:
        raise PermissionError("generated credential directory must be owned and private")
    server_path = directory / "server.json"
    server_info = server_path.lstat()
    if not stat.S_ISREG(server_info.st_mode) or stat.S_ISLNK(server_info.st_mode) or stat.S_IMODE(server_info.st_mode) != 0o600:
        raise PermissionError("server configuration must be a private regular file")
    server = json.loads(server_path.read_text())
    write_private(directory / "worker.json", (json.dumps(worker_config(server), indent=2) + "\n").encode())


def add_remote_worker_config(directory: Path) -> None:
    info = directory.lstat()
    if not stat.S_ISDIR(info.st_mode) or stat.S_ISLNK(info.st_mode) or info.st_uid != os.geteuid() or info.st_mode & 0o077:
        raise PermissionError("generated credential directory must be owned and private")
    server_path = directory / "server.json"
    server_info = server_path.lstat()
    if not stat.S_ISREG(server_info.st_mode) or stat.S_ISLNK(server_info.st_mode) or stat.S_IMODE(server_info.st_mode) != 0o600:
        raise PermissionError("server configuration must be a private regular file")
    server = json.loads(server_path.read_text())
    api = server.get("remote_worker_api")
    if not isinstance(api, dict) or api.get("enabled") is not True or api.get("secret_file") != "/run/factory-secrets/remote-worker-secret":
        raise ValueError("server configuration must enable the Compose remote Worker API")
    write_private(directory / "remote-worker-secret", secrets.token_hex(32).encode())
    try:
        write_private(directory / "remote-worker.json", (json.dumps(remote_worker_config(server), indent=2) + "\n").encode())
    except BaseException:
        (directory / "remote-worker-secret").unlink()
        raise


def create(directory: Path) -> None:
    directory = directory.absolute()
    if directory.exists() or directory.is_symlink():
        raise FileExistsError("generated credential directory already exists; refusing to overwrite")
    directory.mkdir(mode=0o700, parents=True)
    directory_info = directory.lstat()
    if not stat.S_ISDIR(directory_info.st_mode) or stat.S_ISLNK(directory_info.st_mode) or directory_info.st_uid != os.geteuid() or directory_info.st_mode & 0o077:
        directory.rmdir()
        raise PermissionError("generated credential directory must be owned and private")
    os.chmod(directory, 0o700)

    api_key = secrets.token_hex(32)
    operator_token = secrets.token_hex(32)
    submitter_token = secrets.token_hex(32)
    postgres_password = secrets.token_hex(32)
    remote_worker_secret = secrets.token_hex(32).encode()
    config = {
        "mode": "local_process",
        "execution": {"mode": "local"},
        "listen_address": "0.0.0.0:8080",
        "repositories": {"local": "/var/lib/factory/checkouts/local"},
        "harness": {
            "executable": "/usr/local/bin/pi",
            "args": ["-p", "--no-session", "--append-system-prompt", "{system_prompt}", "{task}"],
        },
        "api_key_file": "/etc/factory/api-key",
        "principals": [
            {
                "id": "local-operator",
                "role": "operator",
                "token_file": "/etc/factory/operator-verifier.json",
                "enabled": True,
            },
            {
                "id": "local-owner",
                "role": "submitter",
                "token_file": "/etc/factory/operator-verifier.json",
                "enabled": True,
            }
        ],
        "persistence": {
            "backend": "postgres",
            "dsn": f"postgres://factory:{postgres_password}@postgres:5432/factory?sslmode=disable",
        },
        "workers_enabled": False,
        "remote_worker_api": {"enabled": True, "secret_file": "/run/factory-secrets/remote-worker-secret"},
        "web_ui": {"enabled": True, "operator_id": "local-operator"},
        "limits": limits(),
    }
    password_login = os.environ.get("FACTORY_COMPOSE_PASSWORD_LOGIN") == "1"
    web_accounts = []
    web_credentials = {}
    if password_login:
        config["web_ui"]["password_file"] = "/etc/factory/web-passwords.json"
        for username, principal in (("owner", "local-owner"), ("operator", "local-operator")):
            password = secrets.token_urlsafe(18)
            salt = secrets.token_bytes(16)
            web_accounts.append({"username": username, "principal_id": principal, "salt": salt.hex(), "password_hash": hashlib.pbkdf2_hmac("sha256", password.encode(), salt, 600000).hex()})
            web_credentials[username] = password
    try:
        if password_login:
            write_private(directory / "web-passwords.json", (json.dumps({"version": 1, "accounts": web_accounts}, indent=2) + "\n").encode())
            write_private(directory / "web-credentials.json", (json.dumps(web_credentials, indent=2) + "\n").encode())
        write_private(directory / "server.json", (json.dumps(config, indent=2) + "\n").encode())
        write_private(directory / "worker.json", (json.dumps(worker_config(config), indent=2) + "\n").encode())
        write_private(directory / "remote-worker.json", (json.dumps(remote_worker_config(config), indent=2) + "\n").encode())
        write_private(directory / "remote-worker-secret", remote_worker_secret)
        write_private(directory / "api-key", (api_key + "\n").encode())
        verifier = {
            "version": 1,
            "principals": [
                {"id": "local-operator", "token_sha256": hashlib.sha256(operator_token.encode()).hexdigest()},
                {"id": "local-owner", "token_sha256": hashlib.sha256(submitter_token.encode()).hexdigest()}
            ],
        }
        write_private(directory / "operator-verifier.json", (json.dumps(verifier, indent=2) + "\n").encode())
        write_private(directory / "owner-token", (submitter_token + "\n").encode())
        write_private(directory / "operator-token", (operator_token + "\n").encode())
        write_private(directory / "postgres-password", (postgres_password + "\n").encode())
    except BaseException:
        # Remove only regular generated files; never follow or remove unexpected entries.
        for name in ("web-passwords.json", "web-credentials.json", "server.json", "worker.json", "remote-worker.json", "remote-worker-secret", "api-key", "operator-verifier.json", "owner-token", "operator-token", "postgres-password"):
            try:
                (directory / name).unlink()
            except FileNotFoundError:
                pass
        directory.rmdir()
        raise


def main() -> int:
    root = Path(__file__).resolve().parent.parent
    target = Path(os.environ.get("FACTORY_COMPOSE_CONFIG_DIR", root / ".local" / "factory-compose"))
    try:
        if sys.argv[1:] == ["--worker-config-only"]:
            add_worker_config(target)
            print("Generated private Compose worker configuration under .local/factory-compose.")
            return 0
        if sys.argv[1:] == ["--remote-worker-config-only"]:
            add_remote_worker_config(target)
            print("Generated private Compose remote Worker configuration and secret under .local/factory-compose.")
            return 0
        if sys.argv[1:]:
            raise ValueError("usage: compose-local.py [--worker-config-only|--remote-worker-config-only]")
        target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        parent_info = target.parent.lstat()
        if not stat.S_ISDIR(parent_info.st_mode) or stat.S_ISLNK(parent_info.st_mode) or parent_info.st_uid != os.geteuid() or parent_info.st_mode & 0o077:
            raise PermissionError(".local must be an owned private directory")
        create(target)
    except (OSError, ValueError) as error:
        print(f"Compose setup failed: {error}", file=sys.stderr)
        return 1
    print("Generated private Compose credentials and configuration under .local/factory-compose.")
    print("Keep this directory private; setup does not display credential values.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
