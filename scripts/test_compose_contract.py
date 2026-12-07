#!/usr/bin/env python3
"""Check the public Compose entry points without starting containers."""

import json
import os
from pathlib import Path
import subprocess
import unittest

ROOT = Path(__file__).resolve().parent.parent


class ComposeContract(unittest.TestCase):
    def config(self, development=False, ui_port=None):
        command = ["docker", "compose", "--env-file", os.devnull, "-f", "docker-compose.yaml"]
        if development:
            command += ["-f", "docker-compose.dev.yaml"]
        env = dict(os.environ, POSTGRES_PASSWORD="synthetic-compose-validation-only")
        if ui_port is not None:
            env["FACTORY_UI_PORT"] = str(ui_port)
        result = subprocess.run(command + ["config", "--format", "json"], cwd=ROOT, env=env, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def test_database_password_is_required(self):
        for password in (None, ""):
            with self.subTest(password=password):
                env = dict(os.environ)
                env.pop("POSTGRES_PASSWORD", None)
                if password is not None:
                    env["POSTGRES_PASSWORD"] = password
                result = subprocess.run(["docker", "compose", "--env-file", os.devnull, "-f", "docker-compose.yaml", "config", "--quiet"], cwd=ROOT, env=env, capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("POSTGRES_PASSWORD", result.stderr)

    def test_production_has_three_product_services(self):
        services = self.config()["services"]
        self.assertEqual({"controller", "worker", "ui", "postgres"}, services.keys())
        self.assertNotIn("ports", services["controller"])
        self.assertNotIn("ports", services["worker"])
        self.assertTrue(services["ui"]["ports"])
        self.assertEqual(services["controller"]["build"]["target"], "controller")
        self.assertEqual(services["worker"]["build"]["target"], "pi-worker")

    def test_product_services_have_no_setup_dependencies(self):
        services = self.config(development=True)["services"]
        self.assertEqual(set(services["worker"].get("depends_on", {})), {"controller"})
        self.assertEqual(set(services["controller"].get("depends_on", {})), {"postgres"})
        for name in ("controller", "worker"):
            for mount in services[name]["volumes"]:
                self.assertEqual(mount["type"], "bind", (name, mount["target"]))
                self.assertFalse(mount.get("bind", {}).get("create_host_path", False))

    def test_custom_development_port_reaches_hot_reload(self):
        ui = self.config(development=True, ui_port=18446)["services"]["ui"]
        self.assertEqual(str(ui["ports"][0]["published"]), "18446")
        self.assertEqual(str(ui["environment"]["FACTORY_UI_PORT"]), "18446")

    def test_preview_routes_reach_controller_in_both_modes(self):
        for name in ("web-service.Caddyfile", "web-service.dev.Caddyfile"):
            with self.subTest(config=name):
                matcher = next(line for line in (ROOT / "scripts" / name).read_text().splitlines() if "@controller path " in line)
                paths = matcher.split()[2:]
                self.assertIn("/ui/preview", paths)
                self.assertIn("/ui/preview/*", paths)

    def test_development_watches_each_product_service(self):
        services = self.config(development=True)["services"]
        for name in ("controller", "worker", "ui"):
            self.assertTrue(services[name]["develop"]["watch"], name)


if __name__ == "__main__":
    unittest.main()
