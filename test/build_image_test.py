"""Offline build contracts. Run: python3 test/build_image_test.py

The docker shim only records arguments and Dockerfile bytes; it never builds,
connects to a daemon, or publishes images. Package installation is not tested.
"""

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class BuildImageTest(unittest.TestCase):
    def capture_build(self, version="3.0.30", arch="all"):
        with tempfile.TemporaryDirectory(prefix="image-contract-") as directory:
            work = Path(directory)
            shim = work / "bin"
            shim.mkdir()
            docker = shim / "docker"
            docker.write_text('''#!/bin/sh
set -eu
case "$*" in
  "buildx inspect whatap-operator-builder"|"buildx use whatap-operator-builder") exit 0 ;;
  "buildx build "*)
    printf '%s\\n' "$@" > args.txt
    cp Dockerfile.cross captured.Dockerfile
    ;;
  *) exit 91 ;;
esac
''')
            docker.chmod(0o755)
            shutil.copyfile(ROOT / "build.sh", work / "build.sh")
            env = dict(os.environ, PATH=f"{shim}:/usr/bin:/bin")
            result = subprocess.run(
                ["/bin/bash", "build.sh", version, arch, "registry.example/test"],
                cwd=work, env=env, capture_output=True, text=True, timeout=10,
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertFalse((work / "Dockerfile.cross").exists())
            return (work / "captured.Dockerfile").read_text(), (work / "args.txt").read_text().splitlines()

    def test_runtime_security_floor(self):
        generated, _ = self.capture_build()
        for name, text in [("Dockerfile", (ROOT / "Dockerfile").read_text()),
                           ("Dockerfile.cross", generated)]:
            with self.subTest(recipe=name):
                runtime = text[text.rindex("FROM "):].splitlines()
                self.assertEqual(runtime[0], "FROM alpine:3.25")
                self.assertIn(
                    "RUN apk upgrade --no-cache && apk add --no-cache 'busybox>=1.38.0-r12' curl ca-certificates",
                    runtime,
                )
                self.assertIn("USER 65532:65532", runtime)
                self.assertIn('ENTRYPOINT ["/manager"]', runtime)
                self.assertIn("COPY --from=builder /workspace/manager .", runtime)
                self.assertIn("WORKDIR /", runtime)

    def test_builder_matches_module_toolchain(self):
        generated, _ = self.capture_build()
        toolchain = next(line.split()[1].removeprefix("go") for line in
                         (ROOT / "go.mod").read_text().splitlines()
                         if line.startswith("toolchain "))
        self.assertEqual(toolchain, "1.26.12")
        self.assertIn(f"golang:{toolchain} AS builder", generated)
        self.assertIn(f"golang:{toolchain} AS builder", (ROOT / "Dockerfile").read_text())

    def test_http_module_security_floor(self):
        version = next(line.split()[1].removeprefix("v") for line in
                       (ROOT / "go.mod").read_text().splitlines()
                       if line.strip().startswith("golang.org/x/net "))
        self.assertGreaterEqual(tuple(map(int, version.split("."))), (0, 64, 0))

    def test_release_tags_and_platforms(self):
        for arch, platforms in [("all", "linux/arm64,linux/amd64"),
                                ("amd64", "linux/amd64"), ("arm64", "linux/arm64")]:
            with self.subTest(arch=arch):
                _, args = self.capture_build(arch=arch)
                self.assertEqual(args[:3], ["buildx", "build", "--push"])
                self.assertIn(f"--platform={platforms}", args)
                self.assertEqual([args[i + 1] for i, arg in enumerate(args) if arg == "--tag"],
                                 ["registry.example/test/whatap-operator:3.0.30",
                                  "registry.example/test/whatap-operator:latest"])
                self.assertIn("VERSION=3.0.30", args)
                self.assertEqual(args[-3:], ["-f", "Dockerfile.cross", "."])

    def test_prereleases_do_not_tag_latest(self):
        for suffix in ["dev", "rc1", "alpha1", "beta1", "snapshot", "SNAPSHOT"]:
            with self.subTest(suffix=suffix):
                _, args = self.capture_build(version=f"3.0.30-{suffix}")
                self.assertEqual([args[i + 1] for i, arg in enumerate(args) if arg == "--tag"],
                                 [f"registry.example/test/whatap-operator:3.0.30-{suffix}"])


if __name__ == "__main__":
    unittest.main(verbosity=2)
