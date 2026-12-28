#!/usr/bin/env python3
"""Start an isolated Factory dashboard server behind a loopback HTTPS proxy."""

from __future__ import annotations

import argparse
import base64
import hashlib
import html
import http.client
import http.server
import json
import os
from pathlib import Path
import re
import secrets
import signal
import socket
import sqlite3
import ssl
import subprocess
import tempfile
import threading
import time
from urllib.parse import parse_qs, urlencode, urlsplit


class ProxyServer(http.server.ThreadingHTTPServer):
    def handle_error(self, _request: object, _client_address: object) -> None:
        pass


class Proxy(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    upstream_port = 0

    def forward(self) -> None:
        parsed = urlsplit(self.path)
        path = parsed.path
        allowed = (
            self.command == "GET" and path in ("/", "/ui", "/ui/", "/ui/session", "/ui/assets/dashboard.css", "/ui/assets/InterVariable.woff2", "/ui/assets/Inter-LICENSE.txt", "/ui/assets/dashboard.js", "/ui/sw.js", "/ui/assets/manifest.webmanifest", "/ui/assets/favicon.svg", "/ui/assets/favicon.png", "/ui/assets/icon-192.png", "/ui/assets/icon-512.png", "/ui/assets/icon-maskable-192.png", "/ui/assets/icon-maskable-512.png", "/ui/assets/offline.html", "/ui/assets/offline.css", "/ui/assets/offline.js") and not parsed.query
            or self.command == "GET" and path in ("/ui/api/v1/jobs", "/ui/api/v1/threads") and parsed.query in ("limit=100", "limit=50", "newest=true&limit=50")
            or self.command == "GET" and path == "/ui/api/v1/operations" and not parsed.query
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/results/[A-Za-z0-9_-]+/(combine|choose)", path) and not parsed.query
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/pictures", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/(?:results/[A-Za-z0-9_-]+/pictures/(?:before|after)|pictures)/[A-Za-z0-9_.%~!*'()-]+", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/pages/[A-Za-z0-9_.%~!*'()-]+/live(/events)?", path)
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/delegations(/[A-Za-z0-9_-]+/cancel)?", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/delegations/[A-Za-z0-9_-]+", path) and not parsed.query
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/pages/[A-Za-z0-9_.%~!*'()-]+/live/comments(/[A-Za-z0-9_-]+/(replies|resolve|reopen))?", path) and not parsed.query
            or self.command == "DELETE" and re.fullmatch(r"/ui/api/v1/folder/notebooks/[A-Za-z0-9_-]+/pages/[A-Za-z0-9_.%~!*'()-]+/live/comments/[A-Za-z0-9_-]+/messages/[A-Za-z0-9_-]+", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/notifications" and parsed.query == "limit=50"
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/threads/[A-Za-z0-9_-]+", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/worker-sessions" and parsed.query in ("limit=50", "limit=50&before_created_at=2025-01-02T23%3A11%3A00Z&before_id=session-48")
            or self.command == "POST" and path == "/ui/api/v1/threads" and not parsed.query
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/threads/[A-Za-z0-9_-]+/(complete|jobs|comments|presence)", path) and not parsed.query
            or self.command == "PUT" and re.fullmatch(r"/ui/api/v1/threads/[A-Za-z0-9_-]+/(priority|labels|position)", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/threads/[A-Za-z0-9_-]+/entries", path) and re.fullmatch(r"limit=100(&after=[A-Za-z0-9_%.-]+)?", parsed.query)
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/jobs/[A-Za-z0-9_-]+/cancel", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/threads" and re.fullmatch(r"limit=50&cursor=[A-Za-z0-9_-]+", parsed.query)
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/threads/[A-Za-z0-9_-]+", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/jobs/[A-Za-z0-9_-]+/(history|events|download)", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/jobs/[A-Za-z0-9_-]+", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/schedules" and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/schedules/[A-Za-z0-9_-]+", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/schedules/[A-Za-z0-9_-]+/runs", path) and parsed.query == "limit=5"
            or self.command == "POST" and path in ("/ui/login", "/ui/logout", "/ui/api/v1/jobs", "/ui/api/v1/threads") and not parsed.query
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/schedules", path) and not parsed.query
            or self.command in ("PATCH", "DELETE") and re.fullmatch(r"/ui/api/v1/schedules/[A-Za-z0-9_-]+", path) and not parsed.query
            or self.command == "POST" and re.fullmatch(r"/ui/api/v1/schedules/[A-Za-z0-9_-]+/run", path) and not parsed.query
            or self.command in ("GET", "POST") and path == "/ui/api/v1/harness" and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/github" and not parsed.query
            or self.command == "DELETE" and path == "/ui/api/v1/github" and not parsed.query
            or self.command == "POST" and path in ("/ui/api/v1/github/token", "/ui/api/v1/github/projects") and not parsed.query
            or self.command == "DELETE" and re.fullmatch(r"/ui/api/v1/github/projects/[A-Za-z0-9_.-]+", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/intake" and not parsed.query
            or self.command == "PUT" and re.fullmatch(r"/ui/api/v1/intake/[A-Za-z0-9_.-]+", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/projects/access" and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/project-groups" and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/api/v1/assets/[A-Za-z0-9-]+", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/calendar" and re.fullmatch(r"from=[0-9-]{10}&to=[0-9-]{10}&time_zone=[A-Za-z0-9_%+-]+", parsed.query)
            or self.command == "POST" and path == "/ui/api/v1/events" and not parsed.query
            or self.command in ("GET", "PUT") and re.fullmatch(r"/ui/api/v1/events/[A-Za-z0-9_-]+(/occurrences/[0-9-]{10})?", path) and not parsed.query
            or self.command == "DELETE" and re.fullmatch(r"/ui/api/v1/events/[A-Za-z0-9_-]+(/occurrences/[0-9-]{10})?", path) and re.fullmatch(r"revision=[0-9]+", parsed.query)
            or self.command in ("GET", "PUT", "DELETE") and re.fullmatch(r"/ui/api/v1/project-(groups|folders)/[A-Za-z0-9_.%-]+/canvas", path) and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/teammates" and not parsed.query
            or self.command == "POST" and path in ("/ui/api/v1/teammates", "/ui/api/v1/teammates/reset", "/ui/api/v1/teammates/remove", "/ui/api/v1/teammates/team-name", "/ui/api/v1/teammates/member-invites", "/ui/api/v1/teammates/two-step/reset", "/ui/api/v1/account/password", "/ui/api/v1/account/name") and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/account/two-step" and not parsed.query
            or self.command == "POST" and path in ("/ui/login/code", "/ui/api/v1/account/two-step/start", "/ui/api/v1/account/two-step/enable", "/ui/api/v1/account/two-step/disable", "/ui/api/v1/account/two-step/recovery-codes") and not parsed.query
            or self.command == "GET" and path in ("/ui/invite", "/ui/api/v1/invites") and not parsed.query
            or self.command == "POST" and path in ("/ui/api/v1/invites", "/ui/api/v1/invites/revoke", "/ui/api/v1/invites/check", "/ui/api/v1/invites/accept") and not parsed.query
            or self.command == "POST" and re.fullmatch(r"/ui/sign-in/(google|github|oidc)/start", path) and not parsed.query
            or self.command == "GET" and re.fullmatch(r"/ui/sign-in/(google|github|oidc)/callback", path) and re.fullmatch(r"[A-Za-z0-9_.%=&+-]*", parsed.query)
            or self.command in ("GET", "PUT") and path == "/ui/api/v1/teammates/sign-in" and not parsed.query
            or self.command == "POST" and path == "/ui/api/v1/teammates/sign-in/test" and not parsed.query
            or self.command == "GET" and path == "/ui/api/v1/account/sign-in" and not parsed.query
            or self.command in ("GET", "POST") and path == "/ui/api/v1/account/agents" and not parsed.query
            or self.command == "POST" and path in ("/ui/api/v1/account/agents/remove", "/ui/api/mcp") and not parsed.query
            or self.command == "POST" and path in ("/ui/api/v1/account/sign-in/link", "/ui/api/v1/account/sign-in/unlink") and not parsed.query
        )
        if not allowed:
            self.send_error(404)
            return
        # Longer than the 15 seconds between an event stream's heartbeats, so the proxy never drops a quiet stream.
        upstream = http.client.HTTPConnection("127.0.0.1", self.upstream_port, timeout=30)
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        headers = {
            key: value
            for key, value in self.headers.items()
            if key.lower() not in ("connection", "transfer-encoding")
        }
        try:
            upstream.request(self.command, self.path, body=body, headers=headers)
            response = upstream.getresponse()
            is_stream = response.getheader("Content-Type", "").startswith("text/event-stream")
            self.send_response(response.status)
            for key, value in response.getheaders():
                if key.lower() not in ("connection", "transfer-encoding", "date", "server", "content-length"):
                    self.send_header(key, value)
            if is_stream:
                self.end_headers()
                while chunk := response.read1(4096):
                    self.wfile.write(chunk)
                    self.wfile.flush()
            else:
                payload = response.read()
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)
        finally:
            upstream.close()

    do_GET = forward
    do_POST = forward
    do_PUT = forward
    do_PATCH = forward
    do_DELETE = forward

    def log_message(self, *_args: object) -> None:
        pass


def b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


class FakeSignInProvider(http.server.BaseHTTPRequestHandler):
    """A stand-in for Google, GitHub and team sign-in, used only by the provider sign-in browser tests.

    Its pages let the test choose who signs in; its token endpoint checks the PKCE verifier, and
    Google's ID token is signed with a disposable RSA key through the openssl command.
    """

    protocol_version = "HTTP/1.1"
    origin = ""
    key_file = Path()
    modulus = b""
    clients: dict[str, tuple[str, str]] = {}
    # Who can sign in at each provider: (subject or numeric ID, email or login).
    people = {
        "google": [("google-operator", "operator@example.com"), ("google-newcomer", "newcomer@example.com")],
        "oidc": [("team-owner", "owner@example.org"), ("team-member", "member@example.org")],
        "github": [("9001", "octo-operator"), ("9002", "octo-newcomer")],
    }
    pending: dict[str, dict[str, str]] = {}
    grants: dict[str, dict[str, str]] = {}
    tokens: dict[str, tuple[str, str]] = {}
    lock = threading.Lock()

    def reply(self, status: int, body: bytes, content_type: str, extra: dict[str, str] | None = None) -> None:
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        for key, value in (extra or {}).items():
            self.send_header(key, value)
        self.end_headers()
        self.wfile.write(body)

    def reply_json(self, status: int, value: object) -> None:
        self.reply(status, json.dumps(value).encode(), "application/json")

    def form(self) -> dict[str, str]:
        body = self.rfile.read(int(self.headers.get("Content-Length", "0"))).decode()
        return {key: values[0] for key, values in parse_qs(body).items() if len(values) == 1}

    def do_GET(self) -> None:
        parsed = urlsplit(self.path)
        provider, _, action = parsed.path.strip("/").partition("/")
        if provider not in self.clients:
            self.reply(404, b"", "text/plain")
            return
        if provider == "oidc" and action == ".well-known/openid-configuration":
            issuer = self.origin + "/oidc"
            self.reply_json(200, {"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys"})
        elif action == "authorize":
            query = {key: values[0] for key, values in parse_qs(parsed.query).items()}
            client_id, _ = self.clients[provider]
            if query.get("client_id") != client_id or query.get("response_type") != "code" or query.get("code_challenge_method") != "S256" or not query.get("state") or not query.get("code_challenge") or not query.get("redirect_uri", "").startswith("https://") or provider != "github" and not query.get("nonce"):
                self.reply(400, b"bad authorization request", "text/plain")
                return
            request = secrets.token_urlsafe(16)
            with self.lock:
                self.pending[request] = query
            name = {"google": "Google", "github": "GitHub", "oidc": "Authentik"}[provider]
            choices = "".join(
                f'<button name="who" value="{index}">{html.escape(label)}</button>' for index, (_, label) in enumerate(self.people[provider])
            )
            page = (
                f'<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Fake {name} sign-in</title></head>'
                f'<body><main><h1>Fake {name}: choose an account</h1><p>Factory browser test stand-in.</p>'
                f'<form method="post" action="/{provider}/approve"><input type="hidden" name="request" value="{request}">{choices}</form></main></body></html>'
            )
            self.reply(200, page.encode(), "text/html; charset=utf-8")
        elif action == "keys" and provider != "github":
            self.reply_json(200, {"keys": [{"kty": "RSA", "kid": "fixture-key", "alg": "RS256", "use": "sig", "n": b64url(self.modulus), "e": "AQAB"}]})
        elif action == "user" and provider == "github":
            with self.lock:
                person = self.tokens.get(self.headers.get("Authorization", "").removeprefix("Bearer "))
            if person is None:
                self.reply_json(401, {"message": "Bad credentials"})
                return
            self.reply_json(200, {"id": int(person[0]), "login": person[1], "email": None})
        else:
            self.reply(404, b"", "text/plain")

    def do_POST(self) -> None:
        provider, _, action = urlsplit(self.path).path.strip("/").partition("/")
        if provider not in self.clients:
            self.reply(404, b"", "text/plain")
            return
        form = self.form()
        if action == "approve":
            with self.lock:
                request = self.pending.pop(form.get("request", ""), None)
            if request is None or form.get("who") not in ("0", "1"):
                self.reply(400, b"unknown request", "text/plain")
                return
            subject, label = self.people[provider][int(form["who"])]
            code = secrets.token_urlsafe(24)
            with self.lock:
                self.grants[code] = {"provider": provider, "challenge": request["code_challenge"], "nonce": request.get("nonce", ""), "redirect_uri": request["redirect_uri"], "subject": subject, "label": label}
            target = request["redirect_uri"] + "?" + urlencode({"code": code, "state": request["state"]})
            self.reply(303, b"", "text/plain", {"Location": target})
        elif action == "token":
            client_id, client_secret = self.clients[provider]
            with self.lock:
                grant = self.grants.pop(form.get("code", ""), None)
            verifier = hashlib.sha256(form.get("code_verifier", "").encode()).digest()
            if provider == "oidc":
                expected = base64.b64encode(f"{client_id}:{client_secret}".encode()).decode()
                authenticated = self.headers.get("Authorization") == "Basic " + expected
            else:
                authenticated = form.get("client_id") == client_id and form.get("client_secret") == client_secret
            if not authenticated or grant is None or grant["provider"] != provider or form.get("redirect_uri") != grant["redirect_uri"] or b64url(verifier) != grant["challenge"]:
                self.reply_json(400, {"error": "invalid_grant"})
                return
            if provider == "github":
                token = secrets.token_urlsafe(24)
                with self.lock:
                    self.tokens[token] = (grant["subject"], grant["label"])
                self.reply_json(200, {"access_token": token, "token_type": "bearer"})
                return
            now = int(time.time())
            header = b64url(json.dumps({"alg": "RS256", "kid": "fixture-key", "typ": "JWT"}).encode())
            claims = b64url(json.dumps({"iss": f"{self.origin}/{provider}", "aud": client_id, "azp": client_id, "sub": grant["subject"], "email": grant["label"], "email_verified": True, "nonce": grant["nonce"], "iat": now, "exp": now + 600}).encode())
            signed = f"{header}.{claims}"
            signature = subprocess.run(["openssl", "dgst", "-sha256", "-sign", str(self.key_file)], input=signed.encode(), capture_output=True, check=True).stdout
            self.reply_json(200, {"access_token": secrets.token_urlsafe(24), "id_token": f"{signed}.{b64url(signature)}", "token_type": "Bearer"})
        else:
            self.reply(404, b"", "text/plain")

    def log_message(self, *_args: object) -> None:
        pass


def free_port(exclude: int | None = None) -> int:
    while True:
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        if port != exclude:
            return port


def stop_fixture(_signum: int, _frame: object) -> None:
    raise SystemExit(0)


def main() -> int:
    signal.signal(signal.SIGINT, stop_fixture)
    signal.signal(signal.SIGTERM, stop_fixture)
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--port", required=True, type=int)
    parser.add_argument("--runtime-file", required=True, type=Path)
    args = parser.parse_args()
    args.runtime_file.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    args.runtime_file.parent.chmod(0o700)
    args.runtime_file.parent.resolve(strict=True)
    if not 1 <= args.port <= 65535:
        raise SystemExit("dashboard E2E proxy port is invalid")
    if args.runtime_file.exists() or args.runtime_file.is_symlink():
        raise SystemExit("refusing to replace an existing dashboard E2E runtime file")
    binary = args.binary.resolve(strict=True)
    if not binary.is_file() or not os.access(binary, os.X_OK):
        raise SystemExit("dashboard E2E requires an executable Factory binary")

    with tempfile.TemporaryDirectory(prefix="factory-dashboard-e2e-") as temporary:
        root = Path(temporary)
        root.chmod(0o700)
        token = secrets.token_hex(32)
        submitter_token = secrets.token_hex(32)
        key = secrets.token_hex(32)
        verifier = root / "principal-verifier.json"
        verifier.write_text(json.dumps({"version": 1, "principals": [
            {"id": "e2e-operator", "token_sha256": hashlib.sha256(token.encode()).hexdigest()},
            {"id": "e2e-submitter", "token_sha256": hashlib.sha256(submitter_token.encode()).hexdigest()},
        ]}))
        verifier.chmod(0o600)
        key_file = root / "api-key"
        key_file.write_text(key)
        key_file.chmod(0o600)

        repository = root / "repository"
        repository.mkdir(mode=0o700)
        subprocess.run(["git", "init", "-q", "-b", "main", str(repository)], check=True)
        subprocess.run(["git", "-C", str(repository), "config", "user.name", "Dashboard E2E"], check=True)
        subprocess.run(["git", "-C", str(repository), "config", "user.email", "dashboard-e2e@example.invalid"], check=True)
        (repository / "README.md").write_text("Disposable dashboard E2E repository.\n")
        (repository / "release.py").write_text('RELEASE_LABEL = "draft"\n')
        subprocess.run(["git", "-C", str(repository), "add", "README.md", "release.py"], check=True)
        subprocess.run(["git", "-C", str(repository), "commit", "-q", "-m", "Initialize fixture repository"], check=True)
        source_edit_task = "Change RELEASE_LABEL in release.py from draft to ready."
        harness = root / "harness.sh"
        harness.write_text(
            "#!/bin/sh\n"
            f'if [ "$2" = "{source_edit_task}" ] && [ -f release.py ]; then\n'
            '    printf \'RELEASE_LABEL = "ready"\\n\' > release.py\n'
            "fi\n"
        )
        harness.chmod(0o700)
        expected_source = root / "expected-release.py"
        expected_source.write_text('RELEASE_LABEL = "ready"\n')
        server_port = free_port(args.port)
        config = {
            "mode": "local_process",
            "listen_address": f"127.0.0.1:{server_port}",
            "repositories": {"fixture": str(repository)},
            "harness": {"executable": str(harness), "args": ["{system_prompt}", "{task}"]},
            "api_key_file": str(key_file),
            "principals": [
                {"id": "e2e-operator", "role": "operator", "token_file": str(verifier), "enabled": True},
                {"id": "e2e-submitter", "role": "submitter", "token_file": str(verifier), "enabled": True},
            ],
            "verification_checks": [["cmp", "-s", "release.py", str(expected_source)]],
            "web_ui": {"enabled": True, "operator_id": "e2e-operator"},
            "persistence": {"backend": "sqlite", "path": str(root / "schedules.db")},
            "workers_enabled": True,
            "limits": {"workers": 1, "queue_capacity": 4, "max_records": 128},
        }
        if os.environ.get("FACTORY_E2E_PASSWORD_LOGIN") == "1":
            accounts = []
            for username, principal, password in (("operator", "e2e-operator", token), ("owner", "e2e-submitter", submitter_token)):
                salt = secrets.token_bytes(16)
                accounts.append({"username": username, "principal_id": principal, "salt": salt.hex(), "password_hash": hashlib.pbkdf2_hmac("sha256", password.encode(), salt, 600000).hex()})
            password_file = root / "passwords.json"
            password_file.write_text(json.dumps({"version": 1, "accounts": accounts}))
            password_file.chmod(0o600)
            config["web_ui"]["password_file"] = str(password_file)
        setup_environment: dict[str, str] = {}
        operator_password = secrets.token_urlsafe(24)
        if os.environ.get("FACTORY_E2E_SETUP_DIR") == "1":
            # Browser-created accounts: the operator account comes from an environment password file, and users can be added.
            setup_directory = root / "setup"
            setup_directory.mkdir(mode=0o700)
            admin_password_file = root / "admin-password"
            admin_password_file.write_text(operator_password + "\n")
            admin_password_file.chmod(0o600)
            config["web_ui"]["setup_directory"] = str(setup_directory)
            # The server key, kept outside the setup directory, seals two-step sign-in secrets.
            server_key_file = root / "model-key-secret"
            server_key_file.write_text(secrets.token_urlsafe(32) + "\n")
            server_key_file.chmod(0o600)
            config["web_ui"]["model_key_secret_file"] = str(server_key_file)
            setup_environment = {"FACTORY_ADMIN_USERNAME": "operator", "FACTORY_ADMIN_PASSWORD_FILE": str(admin_password_file)}
        fake_provider: ProxyServer | None = None
        if os.environ.get("FACTORY_E2E_SIGN_IN_PROVIDERS") == "1":
            # Google, GitHub and team sign-in, pointed at a fake provider on this computer; it needs the setup-directory fixture.
            if os.environ.get("FACTORY_E2E_SETUP_DIR") != "1":
                raise SystemExit("FACTORY_E2E_SIGN_IN_PROVIDERS=1 needs FACTORY_E2E_SETUP_DIR=1")
            providers = {}
            for name in ("google", "github", "oidc"):
                client_secret = secrets.token_urlsafe(24)
                secret_file = root / f"{name}-client-secret"
                secret_file.write_text(client_secret + "\n")
                secret_file.chmod(0o600)
                client_id = f"factory-e2e-{name}"
                FakeSignInProvider.clients[name] = (client_id, client_secret)
                providers[name] = {"client_id": client_id, "client_secret_file": str(secret_file)}
            config["web_ui"]["sign_in_providers"] = providers
            signing_key = root / "fake-provider-key.pem"
            subprocess.run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048", "-out", str(signing_key)], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            modulus = subprocess.run(["openssl", "rsa", "-in", str(signing_key), "-noout", "-modulus"], check=True, capture_output=True, text=True).stdout.strip()
            FakeSignInProvider.key_file = signing_key
            FakeSignInProvider.modulus = bytes.fromhex(modulus.removeprefix("Modulus="))
            fake_provider = ProxyServer(("127.0.0.1", 0), FakeSignInProvider)
            if fake_provider.server_address[1] in (args.port, server_port):
                raise RuntimeError("the fake sign-in provider took a port the test server needs; run again")
            fake_provider.daemon_threads = True
            FakeSignInProvider.origin = f"http://127.0.0.1:{fake_provider.server_address[1]}"
            providers["oidc"].update(name="Authentik", issuer=FakeSignInProvider.origin + "/oidc")
            threading.Thread(target=fake_provider.serve_forever, daemon=True).start()
            setup_environment["FACTORY_SIGN_IN_TEST_ORIGIN"] = FakeSignInProvider.origin
        config_path = root / "server.json"
        config_path.write_text(json.dumps(config))
        config_path.chmod(0o600)

        cert = root / "localhost.crt"
        cert_key = root / "localhost.key"
        subprocess.run(
            [
                "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(cert_key),
                "-out", str(cert), "-days", "1", "-subj", "/CN=localhost",
                "-addext", "subjectAltName=DNS:localhost,IP:127.0.0.1",
            ],
            check=True,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        cert.chmod(0o600)
        cert_key.chmod(0o600)

        server_log = root / "server.log"
        with server_log.open("wb") as log:
            process = subprocess.Popen(
                [str(binary), "server", "--config", str(config_path)],
                cwd=root,
                env={**os.environ, "XDG_STATE_HOME": str(root / "state"), **setup_environment},
                stdout=log,
                stderr=subprocess.STDOUT,
                start_new_session=True,
            )
        proxy: ProxyServer | None = None
        proxy_thread: threading.Thread | None = None
        try:
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    details = server_log.read_text(errors="replace")[-4096:]
                    raise RuntimeError(f"Factory test server exited with status {process.returncode}: {details}")
                try:
                    connection = http.client.HTTPConnection("127.0.0.1", server_port, timeout=0.25)
                    connection.request("GET", "/readyz")
                    response = connection.getresponse()
                    response.read()
                    connection.close()
                    if response.status == 200:
                        break
                except OSError:
                    pass
                time.sleep(0.05)
            else:
                raise RuntimeError("Factory test server did not become ready")

            with sqlite3.connect(root / "schedules.db") as database:
                at = "2025-01-01T00:00:00Z"
                for sequence in range(1, 55):
                    owner = "e2e-operator" if sequence in (2, 54) else "e2e-submitter"
                    thread_id, job_id = f"retained-thread-{sequence}", f"retained-job-{sequence}"
                    database.execute(
                        "INSERT INTO factory_jobs (id,request_json,status,created_at,updated_at,queue_sequence,submitter) VALUES (?,?,'succeeded',?,?,?,?)",
                        (job_id, '{"repository":"fixture","task":"Private fixture task"}', at, at, sequence, owner),
                    )
                    database.execute("INSERT INTO factory_threads (id,submitter,created_at,initial_job_id) VALUES (?,?,?,?)", (thread_id, owner, at, job_id))
                    database.execute("INSERT INTO factory_thread_jobs (thread_id,job_id,position,created_at) VALUES (?,?,1,?)", (thread_id, job_id, at))
                # A pending occurrence lets the real dispatcher admit a Job without waiting for a cron boundary.
                occurrence = "2025-01-01T00:00:00Z"
                database.execute(
                    "INSERT INTO factory_schedules "
                    "(id,owner,cron,repository,task,status,revision,created_at,updated_at,next_occurrence_at,pending_occurrence_at) "
                    "VALUES (?,?,?,?,?,'active',1,?,?,?,?)",
                    ("fixture-schedule-run", "e2e-operator", "0 0 1 1 *", "fixture", source_edit_task,
                     "2024-12-31T00:00:00Z", "2024-12-31T00:00:00Z", occurrence, occurrence),
                )
                database.execute("DROP INDEX IF EXISTS factory_worker_sessions_one_active_principal")
                database.execute("DROP INDEX IF EXISTS factory_worker_sessions_principal_boot")
                sessions = [("session-latest", "worker-zeta", "hidden-boot-id", "active", "2025-01-03T00:00:00Z", None, None)]
                sessions.extend(
                    (f"session-{index}", f"worker-{index}", "hidden-boot-id", "active", f"2025-01-02T{23 - (index // 60):02d}:{59 - (index % 60):02d}:00Z", None, None)
                    for index in range(49)
                )
                sessions.extend([
                    ("session-first", "worker-alpha", "hidden-boot-id", "retired", "2025-01-02T00:00:00Z", "2025-01-02T00:01:00Z", "2025-01-02T00:00:30Z"),
                    ("session-oldest", "worker-beta", "hidden-boot-id", "active", "2025-01-01T00:00:00Z", None, "2025-01-01T00:00:30Z"),
                ])
                database.executemany(
                    "INSERT INTO factory_worker_sessions (id,principal_id,boot_id,status,created_at,retired_at,heartbeat_at) VALUES (?,?,?,?,?,?,?)",
                    sessions,
                )
            Proxy.upstream_port = server_port
            proxy = ProxyServer(("127.0.0.1", args.port), Proxy)
            proxy.daemon_threads = True
            tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            tls.load_cert_chain(cert, cert_key)
            proxy.socket = tls.wrap_socket(proxy.socket, server_side=True)
            proxy_thread = threading.Thread(target=proxy.serve_forever, daemon=True)
            proxy_thread.start()
            runtime_data = json.dumps({"url": f"https://127.0.0.1:{proxy.server_address[1]}", "token": token, "submitterToken": submitter_token, "operatorPassword": operator_password, "fixture_pid": os.getpid(), "server_pid": process.pid}).encode()
            descriptor = os.open(args.runtime_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            with os.fdopen(descriptor, "wb") as runtime_output:
                runtime_output.write(runtime_data)
                runtime_output.flush()
                os.fsync(runtime_output.fileno())
            while process.poll() is None:
                time.sleep(0.2)
        finally:
            if proxy is not None:
                proxy.shutdown()
                proxy.server_close()
            if fake_provider is not None:
                fake_provider.shutdown()
                fake_provider.server_close()
            if proxy_thread is not None:
                proxy_thread.join(timeout=5)
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGTERM)
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)
                    process.wait(timeout=5)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
