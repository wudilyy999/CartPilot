import unittest

from render import resources


class SecretVolumeTest(unittest.TestCase):
    def test_secret_key_and_mount_relative_paths(self):
        secrets = {"signing_key": {"file": "keys/public.pem"}}
        for reference, expected in [
            ({"source": "signing_key"}, "signing_key"),
            ({"source": "signing_key", "target": "public.pem"}, "public.pem"),
            ({"source": "signing_key", "target": "/run/secrets/jwt/public.pem"}, "jwt/public.pem"),
        ]:
            with self.subTest(reference=reference):
                service = {"image": "local", "secrets": [reference]}
                job, = resources("platform-migrate", service, secrets)
                pod = job["spec"]["template"]["spec"]
                volume, = pod["volumes"]
                mount, = pod["containers"][0]["volumeMounts"]
                self.assertEqual(volume["secret"]["items"], [{"key": "public.pem", "path": expected}])
                self.assertEqual(mount, {"name": volume["name"], "mountPath": "/run/secrets", "readOnly": True})

    def test_target_must_name_a_file_within_volume(self):
        secrets = {"key": {"file": "keys/key"}}
        for target in ("/elsewhere/key", "../outside", "/run/secrets"):
            with self.subTest(target=target):
                service = {"image": "local", "secrets": [{"source": "key", "target": target}]}
                with self.assertRaises(ValueError):
                    resources("platform-migrate", service, secrets)
