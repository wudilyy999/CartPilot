"""从本仓 Compose 生成内网集成环境的应用与迁移清单，只引用密钥名。"""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import subprocess
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parents[2]


def pinned_image(image):
    return re.fullmatch(r"[^\s@]+@sha256:[0-9a-f]{64}", image) is not None


def migration_name(spec):
    image = spec["template"]["spec"]["containers"][0]["image"]
    prefix = "platform-migrate" if pinned_image(image) else "platform-migrate-preview"
    encoded = json.dumps(spec, sort_keys=True, separators=(",", ":")).encode()
    return prefix + "-" + hashlib.sha256(encoded).hexdigest()[:24]


def resources(name, service, secrets):
    env = service.get("environment", {})
    labels = {"app.kubernetes.io/name": name}
    command = service.get("command", [])
    job = name == "platform-migrate"
    pod = {"automountServiceAccountToken": False, "terminationGracePeriodSeconds": 30}
    app = {"name": name, "image": service["image"], "args": command,
           "env": [{"name": k, "value": str(v).replace("$$", "$")} for k, v in sorted(env.items())]}
    if refs := service.get("secrets"):
        mount = PurePosixPath("/run/secrets")
        items = []
        for ref in refs:
            source = ref["source"]
            target = mount / ref.get("target", source)
            path = target.relative_to(mount)
            if not path.parts or ".." in path.parts:
                raise ValueError(f"{name}: Secret {source} 的目标须为 {mount} 下的文件: {target}")
            items.append({"key": Path(secrets[source]["file"]).name, "path": str(path)})
        pod["volumes"] = [{"name": "keys", "secret": {"secretName": "voyacart-platform", "items": items}}]
        app["volumeMounts"] = [{"name": "keys", "mountPath": str(mount), "readOnly": True}]
    pod["containers"] = [app]
    template = {"metadata": {"labels": labels}, "spec": pod}
    meta = {"name": name, "labels": labels}
    if job:
        pod["restartPolicy"] = "Never"
        spec = {"backoffLimit": 1, "activeDeadlineSeconds": 2450, "template": template}
        meta["name"] = migration_name(spec)
        return [{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta, "spec": spec}]
    ports = {int(m[1]) for v in env.values() if (m := re.fullmatch(r"0\.0\.0\.0:(\d+)", str(v)))}
    if name.endswith("-web"):
        ports = {8080}
        probe = {"path": "/", "port": 8080}
    else:
        health = next(x for x in service["healthcheck"]["test"] if x.startswith("http://"))
        url = urlsplit(health)
        probe = {"path": url.path, "port": url.port}
        ports.add(url.port)
    app["ports"] = [{"containerPort": port} for port in sorted(ports)]
    app["readinessProbe"] = {"httpGet": probe, "periodSeconds": 5, "timeoutSeconds": 3}
    app["startupProbe"] = {"httpGet": probe, "periodSeconds": 5, "failureThreshold": 60}
    # 存储暂时不可达应摘流。进程存活单独用 TCP 检测，防止持续重启。
    app["livenessProbe"] = {"tcpSocket": {"port": probe["port"]}, "periodSeconds": 15}
    app["resources"] = {"requests": {"cpu": "50m", "memory": "48Mi"}}
    return [
        {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": meta,
         "spec": {"replicas": 1, "selector": {"matchLabels": labels}, "template": template}},
        {"apiVersion": "v1", "kind": "Service", "metadata": meta,
         "spec": {"selector": labels, "ports": [{"name": f"tcp-{p}", "port": p} for p in sorted(ports)]}},
    ]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--platform-image", help="发布使用仓库名@sha256:摘要；省略时仅生成本地预览")
    args = parser.parse_args()
    dest = args.output
    env = {"PATH": os.environ["PATH"], "HOME": str(Path.home())}
    if args.platform_image is not None:
        if not pinned_image(args.platform_image):
            parser.error("--platform-image 需要固定 sha256 镜像摘要")
        env["VC_PLATFORM_IMAGE"] = args.platform_image
    files = ["-f", "deploy/compose/docker-compose.yml", "-f", "deploy/compose/docker-compose.platform.yml"]
    # 使用版本化的默认配置，避免把操作者环境变量或 .env 中的值带入清单。
    compose = json.loads(subprocess.check_output(
        ["docker", "compose", "--env-file", os.devnull, *files, "--profile", "*", "config", "--format", "json"],
        cwd=ROOT, env=env))
    apps = []
    dest.mkdir(parents=True, exist_ok=True)
    for name, service in sorted(compose["services"].items()):
        if service["image"] != compose["services"]["platform-migrate"]["image"] and not name.endswith("-web"):
            continue
        docs = resources(name, service, compose["secrets"])
        if name == "platform-migrate":
            (dest / "migration.yaml").write_text(json.dumps(docs[0], indent=2, ensure_ascii=False) + "\n")
        else:
            apps.extend(docs)
    (dest / "applications.yaml").write_text("\n---\n".join(json.dumps(d, ensure_ascii=False) for d in apps) + "\n")
    (dest / "kustomization.yaml").write_text(
        "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [applications.yaml]\n")


if __name__ == "__main__":
    main()
