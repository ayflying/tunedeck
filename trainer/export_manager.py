"""异步模型融合与导出任务管理器：负责子进程调度、进度解析、增量日志与安全中止。"""

from __future__ import annotations

import json
import os
import re
import signal
import subprocess
import threading
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from model_downloader import calc_dir_bytes, resolve_download_python

_PROGRESS_RE = re.compile(r"\[EXPORT_PROGRESS\]\s+pct=([0-9.]+)\s+stage=([^|\r\n]+)(?:\s*\|\s*(.*))?")


def parse_export_progress_line(line: str) -> tuple[float | None, str | None, str | None]:
    """解析 export_runner 输出的结构化进度标记，提取百分比、阶段文案及主产物名。"""
    m = _PROGRESS_RE.search(line)
    if not m:
        return None, None, None
    pct = float(m.group(1))
    stage = m.group(2).strip()
    extra = (m.group(3) or "").strip()
    artifact = None
    if extra.startswith("artifact="):
        artifact = extra.split("=", 1)[1].strip()
    return pct, stage, artifact


def _safe_under(root: Path, rel: str) -> Path:
    cleaned = rel.strip().lstrip("/\\")
    if not cleaned:
        raise ValueError("相对路径不能为空")
    target = (root / cleaned).resolve()
    try:
        target.relative_to(root)
    except ValueError as exc:
        raise ValueError(f"非法路径越界: {rel}") from exc
    return target


@dataclass
class ExportTaskState:
    export_id: str
    output_dir: Path
    log_path: Path
    status: str = "running"
    progress: float = 0.0
    stage_label: str = "准备融合任务"
    artifact_rel: str = ""
    size_bytes: int = 0
    exit_code: int | None = None
    error_message: str = ""
    process: subprocess.Popen[str] | None = None
    stop_requested: bool = False
    lock: threading.Lock = field(default_factory=threading.Lock)

    def snapshot(self) -> dict[str, Any]:
        with self.lock:
            size = self.size_bytes
            if self.status == "running" and self.output_dir.exists():
                size = calc_dir_bytes(self.output_dir)
            return {
                "exportId": self.export_id,
                "status": self.status,
                "progress": round(self.progress, 2),
                "stageLabel": self.stage_label,
                "artifactRelPath": self.artifact_rel,
                "sizeBytes": size,
                "exitCode": self.exit_code,
                "errorMessage": self.error_message,
            }


class ExportManager:
    """单机并发保护的模型融合导出管理器，避免多任务同时展开 16GB FP16 权重撑爆内存。"""

    def __init__(self, output_dir: str) -> None:
        self.output_dir = Path(output_dir).resolve()
        self._lock = threading.Lock()
        self._tasks: dict[str, ExportTaskState] = {}
        self._active_id: str = ""

    @property
    def active_export_id(self) -> str:
        with self._lock:
            return self._active_id

    def start_export(self, payload: dict[str, Any]) -> None:
        export_id = str(payload.get("exportId") or "").strip()
        if not export_id:
            raise ValueError("缺少 exportId")

        model_path = str(payload.get("modelPath") or "").strip()
        if not model_path or not os.path.isdir(model_path):
            raise FileNotFoundError(f"底座模型目录不存在: {model_path}")

        raw_sources = payload.get("sources") or []
        if not isinstance(raw_sources, list) or len(raw_sources) == 0:
            raise ValueError("请至少选择一个已完成的 LoRA 训练任务")

        resolved_sources: list[dict[str, Any]] = []
        for item in raw_sources:
            rel = str(item.get("outputRelDir") or "").strip()
            adapter_dir = _safe_under(self.output_dir, rel)
            if not (adapter_dir / "adapter_config.json").is_file():
                raise FileNotFoundError(f"任务输出目录缺少 adapter_config.json: {rel}")
            weight = float(item.get("weight", 1.0))
            resolved_sources.append(
                {
                    "jobId": str(item.get("jobId") or ""),
                    "jobName": str(item.get("jobName") or ""),
                    "adapterPath": str(adapter_dir),
                    "weight": weight,
                }
            )

        out_dir = _safe_under(self.output_dir, str(payload.get("outputRelDir") or ""))
        log_path = _safe_under(self.output_dir, str(payload.get("logRelPath") or ""))
        out_dir.mkdir(parents=True, exist_ok=True)
        log_path.parent.mkdir(parents=True, exist_ok=True)

        with self._lock:
            if self._active_id:
                raise RuntimeError(f"已有融合导出任务 ({self._active_id}) 正在执行，请等待完成或先停止")
            self._active_id = export_id

        cfg_path = out_dir / ".export_config.json"
        runner_cfg = {
            "exportId": export_id,
            "name": str(payload.get("name") or "tunedeck-merged"),
            "modelName": str(payload.get("modelName") or ""),
            "modelPath": model_path,
            "mergeMethod": str(payload.get("mergeMethod") or "linear"),
            "exportFormat": str(payload.get("exportFormat") or "gguf"),
            "quantization": str(payload.get("quantization") or "q4_k_m"),
            "keepMergedHf": bool(payload.get("keepMergedHf", False)),
            "outputDir": str(out_dir),
            "sources": resolved_sources,
        }
        cfg_path.write_text(json.dumps(runner_cfg, ensure_ascii=False, indent=2), encoding="utf-8")

        state = ExportTaskState(export_id=export_id, output_dir=out_dir, log_path=log_path)
        with self._lock:
            self._tasks[export_id] = state

        thread = threading.Thread(target=self._run_worker, args=(state, cfg_path), daemon=True)
        thread.start()

    def _run_worker(self, state: ExportTaskState, cfg_path: Path) -> None:
        runner_script = Path(__file__).resolve().parent / "export_runner.py"
        python_bin = resolve_download_python()
        cmd = [python_bin, str(runner_script), "--config", str(cfg_path)]

        try:
            with state.log_path.open("w", encoding="utf-8") as log_file:
                log_file.write(f"[TuneDeck Export] 启动融合导出子进程: {' '.join(cmd)}\n")
                log_file.flush()

                proc = subprocess.Popen(
                    cmd,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,
                    text=True,
                    encoding="utf-8",
                    errors="replace",
                    start_new_session=True,
                )
                with state.lock:
                    state.process = proc

                assert proc.stdout is not None
                last_lines: list[str] = []
                for line in proc.stdout:
                    log_file.write(line)
                    log_file.flush()
                    stripped = line.strip()
                    if stripped:
                        last_lines.append(stripped)
                        if len(last_lines) > 20:
                            last_lines.pop(0)

                    pct, stage, artifact = parse_export_progress_line(line)
                    if pct is not None:
                        with state.lock:
                            state.progress = pct
                            if stage:
                                state.stage_label = stage
                            if artifact:
                                state.artifact_rel = artifact

                code = proc.wait()
                final_size = calc_dir_bytes(state.output_dir)
                with state.lock:
                    state.exit_code = code
                    state.size_bytes = final_size
                    if state.stop_requested:
                        state.status = "cancelled"
                        state.stage_label = "已手动停止"
                        state.error_message = "任务已由用户中止"
                    elif code == 0:
                        state.status = "succeeded"
                        state.progress = 100.0
                        state.stage_label = "融合导出完成"
                    else:
                        state.status = "failed"
                        state.stage_label = "导出失败"
                        state.error_message = "\n".join(last_lines[-6:]) or f"融合进程异常退出 (code={code})"
        except Exception as exc:
            with state.lock:
                state.status = "failed"
                state.stage_label = "启动失败"
                state.error_message = str(exc)
        finally:
            if cfg_path.exists():
                try:
                    cfg_path.unlink()
                except OSError:
                    pass
            with self._lock:
                if self._active_id == state.export_id:
                    self._active_id = ""

    def get_status(self, export_id: str) -> dict[str, Any] | None:
        with self._lock:
            state = self._tasks.get(export_id)
        return state.snapshot() if state else None

    def read_logs(self, export_id: str, offset: int) -> dict[str, Any]:
        with self._lock:
            state = self._tasks.get(export_id)
        if not state or not state.log_path.is_file():
            return {"content": "", "nextOffset": offset, "eof": True}

        size = state.log_path.stat().st_size
        pos = max(0, min(offset, size))
        with state.log_path.open("rb") as f:
            f.seek(pos)
            chunk = f.read(256 * 1024)
        next_offset = pos + len(chunk)
        finished = state.status in ("succeeded", "failed", "cancelled")
        return {
            "content": chunk.decode("utf-8", errors="replace"),
            "nextOffset": next_offset,
            "eof": finished and next_offset >= size,
        }

    def stop_export(self, export_id: str) -> bool:
        with self._lock:
            state = self._tasks.get(export_id)
        if not state:
            return False
        with state.lock:
            state.stop_requested = True
            proc = state.process
        if proc and proc.poll() is None:
            try:
                os.killpg(os.getpgid(proc.pid), signal.SIGTERM)
            except Exception:
                proc.terminate()
        return True
