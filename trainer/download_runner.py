"""底座模型下载子进程脚本：隔离第三方 Hub 依赖，支持 ModelScope、HF 国内镜像与 HuggingFace 官方源。"""

from __future__ import annotations

import argparse
import os
import sys
from pathlib import Path

HF_MIRROR_ENDPOINT = "https://hf-mirror.com"
HF_OFFICIAL_ENDPOINT = "https://huggingface.co"


def download_from_modelscope(repo_id: str, local_dir: Path, revision: str, token: str) -> None:
    try:
        from modelscope.hub.snapshot_download import snapshot_download
    except ImportError as exc:
        raise RuntimeError(
            "当前训练环境未安装 modelscope，请升级 trainer 镜像或在虚拟环境中执行 pip install modelscope"
        ) from exc

    if token:
        from modelscope.hub.api import HubApi

        print("[ModelScope] 正在使用访问令牌登录…", flush=True)
        HubApi().login(token)

    print(f"[ModelScope] 开始拉取仓库 {repo_id} -> {local_dir}", flush=True)
    kwargs: dict[str, object] = {
        "model_id": repo_id,
        "local_dir": str(local_dir),
    }
    if revision:
        kwargs["revision"] = revision
    snapshot_download(**kwargs)


def download_from_huggingface(repo_id: str, local_dir: Path, revision: str, token: str, use_mirror: bool) -> None:
    endpoint = HF_MIRROR_ENDPOINT if use_mirror else HF_OFFICIAL_ENDPOINT
    os.environ["HF_ENDPOINT"] = endpoint
    # 显式关闭 hf_transfer 避免部分环境下未装额外依赖导致崩溃
    os.environ.setdefault("HF_HUB_ENABLE_HF_TRANSFER", "0")

    try:
        from huggingface_hub import snapshot_download
    except ImportError as exc:
        raise RuntimeError(
            "当前训练环境未安装 huggingface_hub，请升级 trainer 镜像或在虚拟环境中安装 huggingface_hub"
        ) from exc

    source_label = "HF 国内镜像 (hf-mirror.com)" if use_mirror else "HuggingFace 官方"
    print(f"[{source_label}] 开始拉取仓库 {repo_id} -> {local_dir}", flush=True)
    kwargs: dict[str, object] = {
        "repo_id": repo_id,
        "local_dir": str(local_dir),
    }
    if revision:
        kwargs["revision"] = revision
    if token:
        kwargs["token"] = token
    snapshot_download(**kwargs)


def main() -> int:
    parser = argparse.ArgumentParser(description="TuneDeck base model downloader")
    parser.add_argument("--source", required=True, choices=["modelscope", "hf-mirror", "huggingface"])
    parser.add_argument("--repo-id", required=True)
    parser.add_argument("--local-dir", required=True)
    parser.add_argument("--revision", default="")
    args = parser.parse_args()

    local_dir = Path(args.local_dir).resolve()
    local_dir.mkdir(parents=True, exist_ok=True)

    # 访问令牌只通过进程环境变量传递，不进入命令行参数或日志。
    token = os.environ.get("TUNEDECK_DOWNLOAD_TOKEN", "").strip()

    try:
        if args.source == "modelscope":
            download_from_modelscope(args.repo_id, local_dir, args.revision.strip(), token)
        elif args.source == "hf-mirror":
            download_from_huggingface(args.repo_id, local_dir, args.revision.strip(), token, use_mirror=True)
        else:
            download_from_huggingface(args.repo_id, local_dir, args.revision.strip(), token, use_mirror=False)

        if not (local_dir / "config.json").is_file():
            print(
                "[错误] 下载完成但未找到 config.json。该仓库可能不是标准 HuggingFace/Transformers 权重"
                "（例如 GGUF 仓库无法直接用于 LoRA 微调）。",
                file=sys.stderr,
                flush=True,
            )
            return 2

        print("[完成] 模型权重已全部拉取并通过 config.json 校验。", flush=True)
        return 0
    except Exception as exc:
        print(f"[错误] 下载失败: {exc}", file=sys.stderr, flush=True)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
