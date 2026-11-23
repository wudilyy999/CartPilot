"""等待当前版本的迁移成功后应用已渲染的工作负载。"""
import argparse
import json
from pathlib import Path
import subprocess

from render import migration_name, pinned_image


def deploy(directory, context, namespace):
    raw = (directory / "migration.yaml").read_bytes()
    job = json.loads(raw)
    spec = job["spec"]
    image = spec["template"]["spec"]["containers"][0]["image"]
    if not pinned_image(image) or job["metadata"]["name"] != migration_name(spec):
        raise ValueError("请用固定 sha256 镜像摘要重新生成本版迁移 Job")
    # 等待期间即使再次渲染目录，本次发布仍使用先前读取的同批清单。
    apps = subprocess.check_output(["kubectl", "kustomize", str(directory)])
    kubectl = ["kubectl", "--context", context, "--namespace", namespace]
    subprocess.run([*kubectl, "apply", "-f", "-"], input=raw, check=True)
    subprocess.run([*kubectl, "wait", "--for=condition=complete", "--timeout=42m",
                    "job/" + job["metadata"]["name"]], check=True)
    subprocess.run([*kubectl, "apply", "-f", "-"], input=apps, check=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--context", required=True)
    parser.add_argument("--namespace", required=True)
    args = parser.parse_args()
    deploy(args.directory, args.context, args.namespace)
