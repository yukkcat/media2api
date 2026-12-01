"""Installer behavior tests: Docker and Git are replaced with isolated fakes."""

import base64
import json
import os
import pty
from pathlib import Path
import select
import shutil
import stat
import subprocess
import sys
import tempfile
import time
import unittest


ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "deploy" / "install.sh"
SECRETS = (
    "MEDIA2API_OPERATOR_TOKEN",
    "MEDIA2API_CLIENT_KEY_PEPPER",
    "MEDIA2API_PROVIDER_MASTER_KEY",
)
FAKE_COMMAND = r'''
import json
import os
from pathlib import Path
import shutil
import sys

command = Path(sys.argv[0]).name
args = sys.argv[1:]
with open(os.environ["TEST_COMMAND_LOG"], "a") as output:
    output.write(json.dumps({"command": command, "args": args, "env": {
        key: os.environ.get(key) for key in
        ("API_PORT", "MEDIA2API_IMAGE")
    }}) + "\n")
if command == "docker":
    if args[:2] == ["volume", "ls"]:
        print(os.environ.get("TEST_EXISTING_VOLUME", ""))
    elif args and args[0] == "ps":
        print(os.environ.get("TEST_EXISTING_CONTAINER", ""))
    elif args and args[0] == "compose":
        action = next((arg for arg in args if arg in
                       ("version", "build", "pull", "up", "restart", "stop", "ps", "logs")), "")
        if action in os.environ.get("TEST_FAIL_ACTION", "").split(","):
            print("simulated service failure", file=sys.stderr)
            sys.exit(1)
        if action == "logs":
            print(os.environ.get("TEST_SERVICE_LOGS", ""))
elif command == "git":
    if args[0] == "clone":
        destination = Path(args[-1])
        destination.mkdir(parents=True)
        for name in (".env.example", "compose.yaml", "VERSION"):
            shutil.copyfile(Path(os.environ["TEST_TEMPLATE"]) / name, destination / name)
        (destination / ".git").mkdir()
    elif args[0] == "status":
        print(os.environ.get("TEST_GIT_DIRTY", ""))
    elif args[0] == "rev-parse":
        print("true")
    elif args[0] == "fetch" and os.environ.get("TEST_FAIL_FETCH"):
        sys.exit(1)
'''


class InstallerTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="media2api-installer-test-")
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        self.checkout = self.directory / "deployment"
        self.checkout.mkdir()
        self.template = self.directory / "template"
        self.template.mkdir()
        for name in ("compose.yaml", ".env.example", "VERSION"):
            shutil.copyfile(ROOT / name, self.template / name)
            shutil.copyfile(ROOT / name, self.checkout / name)
        self.bin = self.directory / "bin"
        self.bin.mkdir()
        for name in ("docker", "git"):
            executable = self.bin / name
            executable.write_text(f"#!{sys.executable}\n{FAKE_COMMAND}")
            executable.chmod(0o755)
        self.log = self.directory / "commands.jsonl"
        self.environment = {
            key: value for key, value in os.environ.items()
            if not key.startswith(("MEDIA2API_", "TEST_", "COMPOSE_"))
            and key not in ("API_PORT",)
        }
        self.environment.update(
            PATH=f"{self.bin}{os.pathsep}{os.environ['PATH']}",
            TEST_COMMAND_LOG=str(self.log),
            TEST_TEMPLATE=str(self.template),
        )

    def run_installer(self, *arguments, success=True, directory=None, environment=None):
        result = subprocess.run(
            ["bash", str(SCRIPT), "--install-dir", str(directory or self.checkout), *arguments],
            cwd=self.directory,
            env={**self.environment, **(environment or {})},
            capture_output=True, text=True, timeout=30,
        )
        if success:
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertNotIn("services healthy", result.stdout)
        return result

    def existing_config(self, **overrides):
        values = {
            "API_PORT": "18080",
            "MEDIA2API_IMAGE": "ghcr.io/yukkcat/media2api:latest", "MEDIA2API_INSTALL_REF": "release/testing",
            "POSTGRES_PASSWORD": "preserved-database-password",
            **{key: base64.b64encode(bytes([index + 1]) * 32).decode()
               for index, key in enumerate(SECRETS)},
            **overrides,
        }
        self.config_path.write_text("# User configuration\n" + "".join(
            f"{key}={value}\n" for key, value in values.items()))
        self.config_path.chmod(0o600)
        return values

    @property
    def config_path(self):
        return self.checkout / ".env"

    def read_config(self, directory=None):
        return dict(line.split("=", 1) for line in ((directory or self.checkout) / ".env").read_text().splitlines()
                    if line and not line.startswith("#") and "=" in line)

    def commands(self, command=None):
        calls = [json.loads(line) for line in self.log.read_text().splitlines()] if self.log.exists() else []
        return [call for call in calls if command is None or call["command"] == command]

    def test_fresh_install_creates_private_valid_credentials(self):
        result = self.run_installer("install")
        config = self.read_config()
        self.assertEqual(stat.S_IMODE(self.config_path.stat().st_mode), 0o600)
        for key in SECRETS:
            self.assertEqual(len(base64.b64decode(config[key], validate=True)), 32)
            self.assertNotIn(config[key], result.stdout + result.stderr)
        self.assertEqual(len({config[key] for key in SECRETS}), len(SECRETS))
        self.assertNotEqual(config["POSTGRES_PASSWORD"], "media2api_dev")
        self.assertEqual(config["MEDIA2API_INSTALL_REF"], "main")
        self.assertEqual(config["MEDIA2API_IMAGE"], "ghcr.io/yukkcat/media2api:latest")
        self.assertNotIn("MEDIA2API_VERSION", config)
        calls = self.commands("docker")
        self.assertTrue(any(call["args"][-2:] == ["pull", "api"] for call in calls))
        self.assertTrue(any("up" in call["args"] and "--wait" in call["args"] for call in calls))
        self.assertFalse(any("down" in call["args"] for call in calls))

    def test_lifecycle_actions_leave_configuration_untouched(self):
        self.existing_config()
        before = self.config_path.read_bytes()
        modification_time = self.config_path.stat().st_mtime_ns
        for action in ("status", "logs", "stop", "start", "restart"):
            with self.subTest(action=action):
                self.run_installer(action, environment={"MEDIA2API_API_PORT": "9999"})
                self.assertEqual(self.config_path.read_bytes(), before)
                self.assertEqual(self.config_path.stat().st_mtime_ns, modification_time)
        self.assertFalse(any("build" in call["args"] or "pull" in call["args"] for call in self.commands("docker")))
        self.assertEqual(self.commands("git"), [])

    def test_update_preserves_configuration_and_fetches_saved_ref(self):
        before = self.existing_config()
        self.run_installer("update")
        self.assertEqual(self.read_config(), before)
        self.assertTrue(any(call["args"] == ["fetch", "--depth", "1", "origin", "release/testing"]
                            for call in self.commands("git")))

    def test_explicit_port_override_preserves_other_values(self):
        before = self.existing_config()
        self.run_installer("install", "--port", "28080")
        self.assertEqual(self.read_config(), {**before, "API_PORT": "28080"})
        up = next(call for call in self.commands("docker") if "up" in call["args"])
        self.assertEqual(up["env"]["API_PORT"], "28080")

    def test_tty_install_prompts_for_port_directory_ref_and_image_source(self):
        self.existing_config()
        pid, terminal = pty.fork()
        if pid == 0:
            os.chdir(self.directory)
            os.execvpe("bash", ["bash", str(SCRIPT), "--install-dir", str(self.checkout), "update"],
                       self.environment)

        transcript = b""

        def answer_after(prompt, answer):
            nonlocal transcript
            prompt = prompt.encode()
            deadline = time.monotonic() + 10
            while prompt not in transcript:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    self.fail(f"installer did not show {prompt!r}; output: {transcript!r}")
                readable, _, _ = select.select([terminal], [], [], remaining)
                if not readable:
                    continue
                try:
                    transcript += os.read(terminal, 4096)
                except OSError:
                    break
            self.assertIn(prompt, transcript, f"installer output: {transcript!r}")
            os.write(terminal, answer.encode() + b"\n")

        try:
            answer_after(f"安装目录 [{self.checkout}]:", str(self.checkout))
            answer_after("应用端口 [18080]:", "28080")
            answer_after("Git 分支或版本标签", "v0.1.0")
            answer_after("镜像来源：", "2")
            answer_after("完整镜像地址", "mirror.invalid/ghcr.io/yukkcat/media2api:stable")

            deadline = time.monotonic() + 30
            while True:
                waited, status = os.waitpid(pid, os.WNOHANG)
                if waited == pid:
                    break
                if time.monotonic() >= deadline:
                    os.kill(pid, 9)
                    os.waitpid(pid, 0)
                    self.fail(f"interactive installer timed out; output: {transcript!r}")
                readable, _, _ = select.select([terminal], [], [], 0.2)
                if readable:
                    try:
                        transcript += os.read(terminal, 4096)
                    except OSError:
                        pass
            self.assertTrue(os.WIFEXITED(status), transcript.decode(errors="replace"))
            self.assertEqual(os.WEXITSTATUS(status), 0, transcript.decode(errors="replace"))
        finally:
            os.close(terminal)

        config = self.read_config()
        self.assertEqual(config["API_PORT"], "28080")
        self.assertEqual(config["MEDIA2API_INSTALL_REF"], "v0.1.0")
        self.assertEqual(config["MEDIA2API_IMAGE"], "mirror.invalid/ghcr.io/yukkcat/media2api:stable")
        self.assertNotIn(b" [ghcr.io/yukkcat/media2api:latest]", transcript)
        self.assertTrue(any(call["args"] == ["fetch", "--depth", "1", "origin", "v0.1.0"]
                            for call in self.commands("git")))

    def test_tty_directory_selection_loads_that_deployments_defaults(self):
        original = self.existing_config()
        alternate = self.directory / "alternate-deployment"
        alternate.mkdir()
        for name in ("compose.yaml", ".env.example", "VERSION"):
            shutil.copyfile(self.template / name, alternate / name)
        (alternate / ".git").mkdir()
        alternate_values = {
            **original,
            "API_PORT": "19090",
            "MEDIA2API_IMAGE": "mirror.invalid/media2api:alternate",
            "MEDIA2API_INSTALL_REF": "alternate/ref",
        }
        (alternate / ".env").write_text("".join(
            f"{key}={value}\n" for key, value in alternate_values.items()))

        pid, terminal = pty.fork()
        if pid == 0:
            os.chdir(self.directory)
            os.execvpe("bash", ["bash", str(SCRIPT), "--install-dir", str(self.checkout), "update"],
                       self.environment)

        transcript = b""

        def answer_after(prompt, answer):
            nonlocal transcript
            prompt = prompt.encode()
            deadline = time.monotonic() + 10
            while prompt not in transcript:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    self.fail(f"installer did not show {prompt!r}; output: {transcript!r}")
                readable, _, _ = select.select([terminal], [], [], remaining)
                if readable:
                    try:
                        transcript += os.read(terminal, 4096)
                    except OSError:
                        break
            self.assertIn(prompt, transcript, f"installer output: {transcript!r}")
            os.write(terminal, answer.encode() + b"\n")

        try:
            answer_after(f"安装目录 [{self.checkout}]:", str(alternate))
            answer_after("应用端口 [19090]:", "")
            answer_after("Git 分支或版本标签 [alternate/ref]:", "")
            answer_after("镜像来源：", "2")
            answer_after("完整镜像地址", "")

            deadline = time.monotonic() + 30
            while True:
                waited, status = os.waitpid(pid, os.WNOHANG)
                if waited == pid:
                    break
                if time.monotonic() >= deadline:
                    os.kill(pid, 9)
                    os.waitpid(pid, 0)
                    self.fail(f"interactive installer timed out; output: {transcript!r}")
                readable, _, _ = select.select([terminal], [], [], 0.2)
                if readable:
                    try:
                        transcript += os.read(terminal, 4096)
                    except OSError:
                        pass
            self.assertTrue(os.WIFEXITED(status), transcript.decode(errors="replace"))
            self.assertEqual(os.WEXITSTATUS(status), 0, transcript.decode(errors="replace"))
        finally:
            os.close(terminal)

        self.assertEqual(self.read_config(alternate), alternate_values)
        self.assertEqual(self.read_config(), original)

    def test_non_interactive_flag_skips_prompts_even_with_a_tty(self):
        before = self.existing_config()
        pid, terminal = pty.fork()
        if pid == 0:
            os.chdir(self.directory)
            os.execvpe("bash", ["bash", str(SCRIPT), "--install-dir", str(self.checkout),
                                 "update", "--non-interactive"], self.environment)

        output = b""
        deadline = time.monotonic() + 30
        try:
            while True:
                waited, status = os.waitpid(pid, os.WNOHANG)
                if waited == pid:
                    break
                if time.monotonic() >= deadline:
                    os.kill(pid, 9)
                    os.waitpid(pid, 0)
                    self.fail(f"non-interactive installer timed out; output: {output!r}")
                readable, _, _ = select.select([terminal], [], [], 0.2)
                if readable:
                    try:
                        output += os.read(terminal, 4096)
                    except OSError:
                        pass
            self.assertTrue(os.WIFEXITED(status), output.decode(errors="replace"))
            self.assertEqual(os.WEXITSTATUS(status), 0, output.decode(errors="replace"))
        finally:
            os.close(terminal)

        self.assertNotIn("应用端口".encode(), output)
        self.assertNotIn("镜像来源".encode(), output)
        self.assertEqual(self.read_config(), before)

    def test_missing_secret_is_not_regenerated(self):
        self.existing_config(MEDIA2API_PROVIDER_MASTER_KEY="")
        before = self.config_path.read_bytes()
        result = self.run_installer("update", success=False)
        self.assertIn("restore the original secret", result.stderr)
        self.assertEqual(self.config_path.read_bytes(), before)
        self.assertEqual(self.commands("git"), [])

    def test_missing_configuration_never_created_by_lifecycle(self):
        for action in ("update", "status", "logs", "stop", "start", "restart"):
            with self.subTest(action=action):
                self.run_installer(action, success=False)
                self.assertFalse(self.config_path.exists())

    def test_missing_configuration_with_existing_data_follows_normal_install(self):
        for variable in ("TEST_EXISTING_VOLUME", "TEST_EXISTING_CONTAINER"):
            with self.subTest(variable=variable):
                self.run_installer("install", environment={variable: "existing"})
                self.assertTrue(self.config_path.exists())
                self.assertTrue(any(call["args"][-2:] == ["pull", "api"]
                                     for call in self.commands("docker")))

    def test_health_failure_never_reports_success(self):
        self.existing_config()
        database_error = 'init-db | password authentication failed for user "media2api" (SQLSTATE 28P01)'
        result = self.run_installer("start", success=False, environment={
            "TEST_FAIL_ACTION": "up", "TEST_SERVICE_LOGS": database_error,
        })
        self.assertIn("startup failed", result.stderr)
        self.assertIn(database_error, result.stderr)
        self.assertIn("docs/deployment.md", result.stderr)
        self.assertTrue(any(call["args"][-2:] == ["ps", "--all"] for call in self.commands("docker")))
        self.assertTrue(any(call["args"][-3:] == ["logs", "--no-color", "--tail=50"]
                            for call in self.commands("docker")))

    def test_failed_log_collection_still_reports_startup_failure(self):
        self.existing_config()
        result = self.run_installer("start", success=False, environment={"TEST_FAIL_ACTION": "up,logs"})
        self.assertIn("startup failed; check the logs above", result.stderr)
        self.assertNotIn("service healthy", result.stdout)

    def test_failed_build_does_not_start_services(self):
        self.existing_config()
        self.run_installer("install", "--image", "", success=False, environment={"TEST_FAIL_ACTION": "build"})
        self.assertFalse(any("up" in call["args"] for call in self.commands("docker")))

    def test_random_generation_failure_leaves_no_partial_configuration(self):
        executable = self.bin / "openssl"
        executable.write_text(f"#!{sys.executable}\n" + r'''
import os
from pathlib import Path
import sys
counter = Path(os.environ["TEST_RANDOM_COUNTER"])
count = int(counter.read_text()) + 1 if counter.exists() else 1
counter.write_text(str(count))
if count == int(os.environ["TEST_RANDOM_FAIL_AT"]):
    sys.exit(1)
print("temporary-random-value")
''')
        executable.chmod(0o755)
        counter = self.directory / "random-count"
        for failure_at in (1, 4):
            with self.subTest(failure_at=failure_at):
                counter.unlink(missing_ok=True)
                self.run_installer("install", success=False, environment={
                    "TEST_RANDOM_COUNTER": str(counter), "TEST_RANDOM_FAIL_AT": str(failure_at),
                })
                self.assertFalse(self.config_path.exists())
                self.assertFalse(any("build" in call["args"] or "up" in call["args"]
                                     for call in self.commands("docker")))

    def test_matching_image_pulls_application_image(self):
        self.existing_config()
        self.run_installer("update", "--ref", "v0.1.0-rc.1", "--image", "registry.invalid/media2api:v0.1.0-rc.1")
        config = self.read_config()
        self.assertEqual(config["MEDIA2API_INSTALL_REF"], "v0.1.0-rc.1")
        self.assertNotIn("MEDIA2API_VERSION", config)
        calls = self.commands("docker")
        self.assertTrue(any(call["args"][-2:] == ["pull", "api"] for call in calls))
        self.assertFalse(any(call["args"][-2:] == ["build", "api"] for call in calls))

    def test_explicit_version_ref_selects_matching_published_image(self):
        self.existing_config()
        self.run_installer("update", "--ref", "v0.1.0-rc.1")
        self.assertEqual(self.read_config()["MEDIA2API_IMAGE"], "ghcr.io/yukkcat/media2api:v0.1.0-rc.1")
        self.assertTrue(any(call["args"][-2:] == ["pull", "api"] for call in self.commands("docker")))

    def test_custom_mirror_image_can_use_its_own_tag(self):
        self.existing_config()
        self.run_installer("update", "--ref", "v0.1.0", "--image",
                           "mirror.invalid/ghcr.io/yukkcat/media2api:stable")
        self.assertEqual(self.read_config()["MEDIA2API_IMAGE"],
                         "mirror.invalid/ghcr.io/yukkcat/media2api:stable")
        self.assertTrue(any(call["args"][-2:] == ["pull", "api"] for call in self.commands("docker")))

    def test_changing_ref_preserves_saved_custom_mirror_image(self):
        mirror = "mirror.invalid/ghcr.io/yukkcat/media2api:stable"
        self.existing_config(MEDIA2API_IMAGE=mirror)
        self.run_installer("update", "--ref", "release/testing")
        self.assertEqual(self.read_config()["MEDIA2API_IMAGE"], mirror)

    def test_empty_image_switches_back_to_source_build(self):
        self.existing_config(MEDIA2API_INSTALL_REF="v0.1.0", MEDIA2API_IMAGE="registry.invalid/media2api:v0.1.0")
        self.run_installer("update", "--ref", "main", "--image", "")
        self.assertEqual(self.read_config()["MEDIA2API_IMAGE"], "")
        self.assertTrue(any(call["args"][-2:] == ["build", "api"] for call in self.commands("docker")))

    def test_clone_uses_requested_ref_and_target_directory(self):
        target = self.directory / "fresh installation"
        self.run_installer("install", "--ref", "release/testing", directory=target)
        clone = next(call for call in self.commands("git") if call["args"][0] == "clone")
        self.assertIn("release/testing", clone["args"])
        self.assertEqual(clone["args"][-1], str(target))
        self.assertEqual(self.read_config(target)["MEDIA2API_INSTALL_REF"], "release/testing")

    def test_dirty_checkout_and_failed_fetch_do_not_rebuild(self):
        self.existing_config()
        before = self.config_path.read_bytes()
        for environment in ({"TEST_GIT_DIRTY": " M compose.yaml"}, {"TEST_FAIL_FETCH": "1"}):
            with self.subTest(environment=environment):
                self.run_installer("update", success=False, environment=environment)
                self.assertEqual(self.config_path.read_bytes(), before)
                self.assertFalse(any("build" in call["args"] for call in self.commands("docker")))

    def test_invalid_options_fail_before_touching_configuration(self):
        self.existing_config()
        before = self.config_path.read_bytes()
        for arguments in (("--port", "65536"), ("--port", "bad"), ("--port",),
                          ("--port", ""), ("--ref", ""),
                          ("--unknown",), ("status", "--port", "12345"),
                          ("--service", "api"), ("logs", "--service", "--all")):
            with self.subTest(arguments=arguments):
                self.run_installer(*arguments, success=False)
                self.assertEqual(self.config_path.read_bytes(), before)
        self.assertEqual(self.commands(), [])

    def test_selected_log_service_is_forwarded(self):
        self.existing_config()
        self.run_installer("logs", "--service", "api")
        self.assertTrue(any(call["args"][-4:] == ["logs", "-f", "--tail=200", "api"]
                            for call in self.commands("docker")))


if __name__ == "__main__":
    unittest.main()
