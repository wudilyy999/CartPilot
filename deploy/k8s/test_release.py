import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from release import deploy
from render import resources


IMAGE = "registry.test/platform@sha256:" + "1" * 64


def job(image=IMAGE, command="migrate"):
    return resources("platform-migrate", {"image": image, "command": [command]}, {})[0]


class MigrationReleaseTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.directory = Path(self.tmp.name)
        self.path = self.directory / "migration.yaml"

    def test_immutable_job_name_changes_with_digest_or_template(self):
        name = job()["metadata"]["name"]
        self.assertEqual(name, job()["metadata"]["name"])
        self.assertNotEqual(name, job(IMAGE.replace("1" * 64, "2" * 64))["metadata"]["name"])
        self.assertNotEqual(name, job(command="migrate-v2")["metadata"]["name"])
        self.assertLessEqual(len(name), 63)

    def test_release_waits_for_exact_job_before_applying_snapshot(self):
        manifest = job()
        self.path.write_text(json.dumps(manifest))
        kubectl = ["kubectl", "--context", "int", "--namespace", "vc"]
        with patch("release.subprocess.check_output", return_value=b"apps") as render, patch("release.subprocess.run") as run:
            deploy(self.directory, "int", "vc")
        render.assert_called_once_with(["kubectl", "kustomize", str(self.directory)])
        apply, wait, apps = run.call_args_list
        self.assertEqual(apply.args[0], [*kubectl, "apply", "-f", "-"])
        self.assertEqual(json.loads(apply.kwargs["input"]), manifest)
        self.assertEqual(wait.args[0], [*kubectl, "wait", "--for=condition=complete", "--timeout=42m", "job/" + manifest["metadata"]["name"]])
        self.assertEqual(apps.args[0], apply.args[0])
        self.assertEqual(apps.kwargs["input"], b"apps")
        self.assertTrue(all(c.kwargs["check"] for c in run.call_args_list))

    def test_failed_job_apply_or_wait_blocks_applications(self):
        self.path.write_text(json.dumps(job()))
        for step in (1, 2):
            with self.subTest(step=step), patch("release.subprocess.check_output", return_value=b"apps"), patch("release.subprocess.run") as run:
                run.side_effect = [None] * (step - 1) + [subprocess.CalledProcessError(1, "kubectl")]
                with self.assertRaises(subprocess.CalledProcessError):
                    deploy(self.directory, "int", "vc")
                self.assertEqual(run.call_count, step)

    def test_rejects_preview_and_stale_name_before_cluster_access(self):
        preview = job("platform:local")
        stale = job()
        stale["spec"]["template"]["spec"]["containers"][0]["args"] = ["changed"]
        for manifest in (preview, stale):
            self.path.write_text(json.dumps(manifest))
            with patch("release.subprocess.check_output") as render, patch("release.subprocess.run") as run:
                with self.assertRaises(ValueError):
                    deploy(self.directory, "int", "vc")
                render.assert_not_called()
                run.assert_not_called()
