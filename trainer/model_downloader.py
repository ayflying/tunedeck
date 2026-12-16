"""公共底座模型异步下载与删除管理器：支持断点续传、临时目录原子入库、实时体积统计与安全取消。"""

from __future__ import annotations

import os
import re
import shutil
import signal
import subprocess
import sys
import threading
import time
import uuid
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Callable

# 允许的标准仓库名格式：org/model-name
_REPO_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$")
# 允许的本地单级目录名：禁止隐藏目录、斜杠与路径穿越
_LOCAL_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
_REVISION_RE = re.compile(r"^[A-Za-z0-9._/-]{1,128}$")
_PERCENT_RE = re.compile(r"(?<!\d)(\d{1,3}(?:\.\d+)?)%")

VALID_SOURCES = ("modelscope", "hf-mirror", "huggingface")
STAGING_DIR_NAME = ".downloading"


def _utc_now_iso() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def resolve_download_python() -> str:
    """按优先级探测带 Hub 与推理/融合依赖的 Python 解释器：优先镜像内置隔离环境 /opt/tunedeck-venv。"""
    candidates = [
        os.environ.get("TUNEDECK_DOWNLOAD_PYTHON", "").strip(),
        "/opt/tunedeck-venv/bin/python",
        "/opt/tunedeck-venv/bin/python3",
        "/work/venv/bin/python",
        "/work/venv/bin/python3",
        sys.executable,
        shutil.which("python3") or "",
        shutil.which("python") or "",
    ]
    for path in candidates:
        if path and os.path.isfile(path) and os.access(path, os.X_OK):
            return path
    return shutil.which("python3") or shutil.which("python") or sys.executable


def validate_download_request(
    repo_id: str,
    source: str,
    local_name: str = "",
    revision: str = "",
) -> tuple[str, str, str, str]:
    """校验并规范化底座模型下载参数，防止路径穿越和非法命令参数。"""
    clean_repo = repo_id.strip()
    if not clean_repo or not _REPO_ID_RE.match(clean_repo) or ".." in clean_repo:
        raise ValueError("仓库 ID 格式无效，请填写如 Qwen/Qwen3-8B 的标准仓库名")

    clean_source = (source or "modelscope").strip().lower()
    if clean_source not in VALID_SOURCES:
        raise ValueError(f"不支持的下载源: {clean_source}（仅支持 modelscope / hf-mirror / huggingface）")

    clean_name = local_name.strip()
    if not clean_name:
        clean_name = clean_repo.split("/")[-1]
    if not _LOCAL_NAME_RE.match(clean_name) or clean_name in (".", ".."):
        raise ValueError("本地目录名仅允许字母、数字、点、下划线与短横线，且不能以点开头")

    clean_rev = revision.strip()
    if clean_rev and (not _REVISION_RE.match(clean_rev) or ".." in clean_rev):
        raise ValueError("分支/版本名格式无效")

    return clean_repo, clean_source, clean_name, clean_rev


def calc_dir_bytes(root: Path) -> int:
    """统计目录当前已落盘的总字节数，容忍下载过程中的临时文件改名/消失。"""
    if not root.exists():
        return 0
    total = 0
    for dirpath, _, filenames in os.walk(root):
        for fname in filenames:
            try:
                total += os.path.getsize(os.path.join(dirpath, fname))
            except OSError:
                continue
    return total


@dataclass
class DownloadTask:
    task_id: str
    repo_id: str
    local_name: str
    source: str
    revision: str
    target_path: str
    status: str = "downloading"
    progress: float = 0.0
    downloaded_bytes: int = 0
    error_message: str = ""
    created_at: str = field(default_factory=_utc_now_iso)
    finished_at: str | None = None
    log_path: Path | None = None
    staging_dir: Path | None = None
    process: subprocess.Popen[str] | None = None
    stop_requested: bool = False
    lock: threading.Lock = field(default_factory=threading.Lock)

    def to_dict(self) -> dict[str, Any]:
        with self.lock:
            return {
                "id": self.task_id,
                "repoId": self.repo_id,
                "localName": self.local_name,
                "source": self.source,
                "revision": self.revision,
                "targetPath": self.target_path,
                "status": self.status,
                "progress": round(self.progress, 2),
                "downloadedBytes": self.downloaded_bytes,
                "errorMessage": self.error_message,
                "createdAt": self.created_at,
                "finishedAt": self.finished_at,
            }


def parse_download_progress_line(line: str, task: DownloadTask) -> None:
    """从下载器输出中提取百分比进度（若存在），保持平滑单调体验。"""
    match = _PERCENT_RE.search(line)
    if not match:
        return
    pct = float(match.group(1))
    if 0.0 <= pct <= 100.0:
        with task.lock:
            # 最终 100% 由原子入库完成后统一置位，避免多个分片文件各自到 100% 误报完成。
            task.progress = min(99.0, pct)


class ModelDownloadManager:
    """维护单并发模型拉取队列、原子入库与安全删除，避免并发写爆磁盘或删掉正在训练的底座。"""

    def __init__(
        self,
        models_dir: str,
        work_dir: str,
        is_model_in_use: Callable[[str], bool] | None = None,
        runner_script: Path | None = None,
        python_resolver: Callable[[], str] | None = None,
    ) -> None:
        self.models_dir = Path(models_dir).resolve()
        self.work_dir = Path(work_dir).resolve()
        self._is_model_in_use = is_model_in_use or (lambda _name: False)
        self._runner_script = (runner_script or (Path(__file__).resolve().parent / "download_runner.py")).resolve()
        self._python_resolver = python_resolver or resolve_download_python
        self._lock = threading.Lock()
        self._tasks: dict[str, DownloadTask] = {}
        self._task_order: list[str] = []
        self._active_task_id: str = ""

    def list_tasks(self) -> list[dict[str, Any]]:
        with self._lock:
            ordered = [self._tasks[tid] for tid in reversed(self._task_order) if tid in self._tasks]
        return [t.to_dict() for t in ordered]

    def get_task(self, task_id: str) -> dict[str, Any] | None:
        with self._lock:
            task = self._tasks.get(task_id)
        return task.to_dict() if task else None

    def start_download(self, payload: dict[str, Any]) -> dict[str, Any]:
        repo_id, source, local_name, revision = validate_download_request(
            repo_id=str(payload.get("repoId") or ""),
            source=str(payload.get("source") or "modelscope"),
            local_name=str(payload.get("localName") or ""),
            revision=str(payload.get("revision") or ""),
        )
        token = str(payload.get("token") or "").strip()

        final_dir = self._safe_model_dir(local_name)
        if final_dir.exists() and (final_dir / "config.json").is_file():
            raise ValueError(f"模型目录 {local_name} 已存在，请更换本地目录名或先删除旧模型")

        staging_root = self.models_dir / STAGING_DIR_NAME
        staging_dir = staging_root / local_name
        logs_root = self.work_dir / "downloads"

        # 先校验 /models 是否可写（老编排若仍是 :ro 挂载，能立即给出明确指引）
        try:
            staging_root.mkdir(parents=True, exist_ok=True)
            staging_dir.mkdir(parents=True, exist_ok=True)
            logs_root.mkdir(parents=True, exist_ok=True)
        except OSError as exc:
            raise RuntimeError(
                f"模型目录 {self.models_dir} 不可写，请检查 docker-compose.yml 中 trainer 的 /models 挂载已去掉 :ro ({exc})"
            ) from exc

        task_id = uuid.uuid4().hex[:16]
        log_path = logs_root / f"{task_id}.log"

        with self._lock:
            if self._active_task_id:
                active = self._tasks.get(self._active_task_id)
                if active and active.status in ("queued", "downloading"):
                    raise RuntimeError(
                        f"当前正在拉取模型 {active.local_name}（任务 {active.task_id}），请等待完成或先取消"
                    )
            task = DownloadTask(
                task_id=task_id,
                repo_id=repo_id,
                local_name=local_name,
                source=source,
                revision=revision,
                target_path=f"/models/{local_name}",
                status="downloading",
                downloaded_bytes=calc_dir_bytes(staging_dir),
                log_path=log_path,
                staging_dir=staging_dir,
            )
            self._tasks[task_id] = task
            self._task_order.append(task_id)
            self._active_task_id = task_id

        try:
            python_bin = self._python_resolver()
            cmd = [
                python_bin,
                "-u",
                str(self._runner_script),
                "--source",
                source,
                "--repo-id",
                repo_id,
                "--local-dir",
                str(staging_dir),
            ]
            if revision:
                cmd.extend(["--revision", revision])

            env = os.environ.copy()
            env["PYTHONUNBUFFERED"] = "1"
            if token:
                env["TUNEDECK_DOWNLOAD_TOKEN"] = token
            else:
                env.pop("TUNEDECK_DOWNLOAD_TOKEN", None)

            popen_kwargs: dict[str, Any] = {
                "stdout": subprocess.PIPE,
                "stderr": subprocess.STDOUT,
                "text": True,
                "encoding": "utf-8",
                "errors": "replace",
                "bufsize": 1,
                "env": env,
            }
            if os.name != "nt":
                popen_kwargs["start_new_session"] = True

            proc = subprocess.Popen(cmd, **popen_kwargs)
            with task.lock:
                task.process = proc

            watcher = threading.Thread(target=self._watch_process, args=(task, final_dir), daemon=True)
            watcher.start()
            return task.to_dict()
        except Exception as exc:
            with self._lock:
                if self._active_task_id == task_id:
                    self._active_task_id = ""
            with task.lock:
                task.status = "failed"
                task.error_message = str(exc)
                task.finished_at = _utc_now_iso()
            raise

    def read_logs(self, task_id: str, offset: int) -> dict[str, Any]:
        with self._lock:
            task = self._tasks.get(task_id)
        if not task or not task.log_path or not task.log_path.is_file():
            return {"content": "", "nextOffset": max(0, offset), "eof": True}
        offset = max(0, offset)
        size = task.log_path.stat().st_size
        if offset > size:
            offset = size
        with task.log_path.open("rb") as fh:
            fh.seek(offset)
            chunk = fh.read(256 * 1024)
        next_offset = offset + len(chunk)
        finished = task.status not in ("queued", "downloading")
        return {
            "content": chunk.decode("utf-8", errors="replace"),
            "nextOffset": next_offset,
            "eof": finished and next_offset >= size,
        }

    def cancel_download(self, task_id: str) -> bool:
        with self._lock:
            task = self._tasks.get(task_id)
        if not task:
            return False
        with task.lock:
            task.stop_requested = True
            proc = task.process
        if proc and proc.poll() is None:
            self._terminate_process(proc)
        return True

    def delete_model(self, model_name: str) -> None:
        clean = model_name.strip()
        if not _LOCAL_NAME_RE.match(clean) or clean in (".", ".."):
            raise ValueError("非法的模型目录名")

        with self._lock:
            if self._active_task_id:
                active = self._tasks.get(self._active_task_id)
                if active and active.local_name == clean and active.status in ("queued", "downloading"):
                    raise RuntimeError(f"模型 {clean} 正在下载中，请先取消下载任务")

        if self._is_model_in_use(clean):
            raise RuntimeError(f"模型 {clean} 正被运行中的训练任务使用，请先停止训练再删除")

        target_dir = self._safe_model_dir(clean)
        staging_dir = self.models_dir / STAGING_DIR_NAME / clean
        removed = False
        if target_dir.exists():
            shutil.rmtree(target_dir)
            removed = True
        if staging_dir.exists():
            shutil.rmtree(staging_dir)
            removed = True
        if not removed:
            raise FileNotFoundError(f"模型目录不存在: {clean}")

    def _safe_model_dir(self, local_name: str) -> Path:
        target = (self.models_dir / local_name).resolve()
        try:
            target.relative_to(self.models_dir)
        except ValueError as exc:
            raise ValueError(f"非法越界模型路径: {local_name}") from exc
        if target == self.models_dir or target.parent != self.models_dir:
            raise ValueError(f"模型路径必须位于模型根目录下的一级子目录: {local_name}")
        return target

    def _watch_process(self, task: DownloadTask, final_dir: Path) -> None:
        proc = task.process
        assert proc is not None and task.log_path is not None and task.staging_dir is not None

        stop_sampler = threading.Event()

        def sample_bytes() -> None:
            while not stop_sampler.wait(1.5):
                size = calc_dir_bytes(task.staging_dir)  # type: ignore[arg-type]
                with task.lock:
                    task.downloaded_bytes = size

        sampler = threading.Thread(target=sample_bytes, daemon=True)
        sampler.start()

        tail_lines: list[str] = []
        try:
            with task.log_path.open("a", encoding="utf-8", errors="replace") as log_fh:
                if proc.stdout:
                    # 逐块读取并把 \r 转为 \n，兼顾 tqdm 单行刷新与普通日志输出。
                    buf = ""
                    while True:
                        chunk = proc.stdout.read(1024)
                        if not chunk:
                            break
                        buf += chunk.replace("\r", "\n")
                        while "\n" in buf:
                            line, buf = buf.split("\n", 1)
                            stripped = line.strip()
                            if not stripped:
                                continue
                            log_fh.write(stripped + "\n")
                            log_fh.flush()
                            parse_download_progress_line(stripped, task)
                            tail_lines.append(stripped)
                            if len(tail_lines) > 15:
                                tail_lines.pop(0)
                    if buf.strip():
                        stripped = buf.strip()
                        log_fh.write(stripped + "\n")
                        log_fh.flush()
                        parse_download_progress_line(stripped, task)
                        tail_lines.append(stripped)
                rc = proc.wait()
        finally:
            if proc.stdout:
                proc.stdout.close()
            stop_sampler.set()
            sampler.join(timeout=2.0)

        if task.stop_requested:
            with task.lock:
                task.status = "cancelled"
                task.error_message = "已由管理员手动取消（已下载分片保留在临时目录，重新拉取可断点续传）"
                task.downloaded_bytes = calc_dir_bytes(task.staging_dir)
                task.finished_at = _utc_now_iso()
        elif rc == 0:
            self._finalize_staging(task, final_dir)
        else:
            with task.lock:
                task.status = "failed"
                task.error_message = " | ".join(tail_lines[-3:]) or f"下载进程异常退出 (exit={rc})"
                task.downloaded_bytes = calc_dir_bytes(task.staging_dir)
                task.finished_at = _utc_now_iso()

        with self._lock:
            if self._active_task_id == task.task_id:
                self._active_task_id = ""

    def _finalize_staging(self, task: DownloadTask, final_dir: Path) -> None:
        assert task.staging_dir is not None and task.log_path is not None
        try:
            if not (task.staging_dir / "config.json").is_file():
                raise RuntimeError("下载目录缺少 config.json，无法作为标准微调底座使用")

            # 清理 huggingface_hub 遗留的本地临时元数据缓存目录，保持模型目录整洁。
            cache_dir = task.staging_dir / ".cache"
            if cache_dir.is_dir():
                shutil.rmtree(cache_dir, ignore_errors=True)

            if final_dir.exists():
                raise RuntimeError(f"目标目录 {final_dir.name} 已存在，取消覆盖入库")

            shutil.move(str(task.staging_dir), str(final_dir))
            final_size = calc_dir_bytes(final_dir)
            with task.log_path.open("a", encoding="utf-8", errors="replace") as log_fh:
                log_fh.write(f"[入库] 模型已就绪: {final_dir}\n")
            with task.lock:
                task.status = "succeeded"
                task.progress = 100.0
                task.downloaded_bytes = final_size
                task.error_message = ""
                task.finished_at = _utc_now_iso()
        except Exception as exc:
            with task.log_path.open("a", encoding="utf-8", errors="replace") as log_fh:
                log_fh.write(f"[入库失败] {exc}\n")
            with task.lock:
                task.status = "failed"
                task.error_message = str(exc)
                task.finished_at = _utc_now_iso()

    @staticmethod
    def _terminate_process(proc: subprocess.Popen[str]) -> None:
        if os.name != "nt":
            try:
                os.killpg(os.getpgid(proc.pid), signal.SIGTERM)
            except OSError:
                proc.terminate()
            try:
                proc.wait(timeout=8)
            except subprocess.TimeoutExpired:
                try:
                    os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
                except OSError:
                    proc.kill()
        else:
            proc.terminate()
            try:
                proc.wait(timeout=8)
            except subprocess.TimeoutExpired:
                proc.kill()
