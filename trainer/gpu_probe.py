"""GPU 指标采集模块：通过 nvidia-smi 查询单机显卡显存与利用率。"""

from __future__ import annotations

import shutil
import subprocess
from typing import Any


def query_gpus() -> list[dict[str, Any]]:
    """返回本机所有 NVIDIA GPU 的实时显存、利用率与温度；无 GPU 环境返回空列表。"""
    if not shutil.which("nvidia-smi"):
        return []
    cmd = [
        "nvidia-smi",
        "--query-gpu=name,memory.used,memory.total,utilization.gpu,temperature.gpu",
        "--format=csv,noheader,nounits",
    ]
    try:
        out = subprocess.check_output(cmd, stderr=subprocess.DEVNULL, text=True, timeout=5)
    except Exception:
        return []

    gpus: list[dict[str, Any]] = []
    for raw_line in out.splitlines():
        line = raw_line.strip()
        if not line:
            continue
        parts = [p.strip() for p in line.split(",")]
        if len(parts) < 5:
            continue
        gpus.append(
            {
                "name": parts[0],
                "memoryUsedMb": _to_int(parts[1]),
                "memoryTotalMb": _to_int(parts[2]),
                "utilization": _to_int(parts[3]),
                "temperatureC": _to_float(parts[4]),
            }
        )
    return gpus


def _to_int(val: str) -> int:
    try:
        return int(float(val))
    except ValueError:
        return 0


def _to_float(val: str) -> float:
    try:
        return float(val)
    except ValueError:
        return 0.0
