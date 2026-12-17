"""单卡训练任务执行器：生成用户隔离配置、拉起 LLaMA-Factory、实时解析进度与安全停止。"""

from __future__ import annotations

import json
import os
import re
import shutil
import signal
import subprocess
import threading
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

# 匹配 HuggingFace Trainer 输出的 loss 字典（兼容 4.x 裸数字与 5.x 引号字符串）与训练 tqdm 进度（如 12/27）
_LOSS_RE = re.compile(r"['\"]loss['\"]\s*:\s*['\"]?([0-9]+(?:\.[0-9]+)?(?:[eE][+\-]?[0-9]+)?)['\"]?")
_STEP_RE = re.compile(r"\b(\d+)\s*/\s*(\d+)\s*\[")
_TOTAL_STEPS_RE = re.compile(r"Total optimization steps\s*=\s*(\d+)")
_NON_TRAIN_PROGRESS_KEYWORDS = (
    "loading weights",
    "loading checkpoint",
    "converting format",
    "running tokenizer",
    "generating ",
    "downloading",
    "fetching ",
    "packing ",
    "preprocessing",
    "saving ",
    "map (",
    "examples [",
)


def _is_non_training_progress_line(line: str) -> bool:
    """识别权重加载、分词与数据集转换阶段的 tqdm 进度条，避免误当成训练步数。"""
    lower = line.lower()
    if any(kw in lower for kw in _NON_TRAIN_PROGRESS_KEYWORDS):
        return True
    pct_idx = line.find("%|")
    if pct_idx > 0 and ":" in line[:pct_idx]:
        return True
    return False


@dataclass
class JobState:
    job_id: str
    status: str = "queued"
    progress: float = 0.0
    current_step: int = 0
    total_steps: int = 0
    current_loss: float = 0.0
    exit_code: int | None = None
    error_message: str = ""
    log_path: Path | None = None
    process: subprocess.Popen[str] | None = None
    stop_requested: bool = False
    lock: threading.Lock = field(default_factory=threading.Lock)

    def to_dict(self) -> dict[str, Any]:
        with self.lock:
            return {
                "jobId": self.job_id,
                "status": self.status,
                "progress": round(self.progress, 2),
                "currentStep": self.current_step,
                "totalSteps": self.total_steps,
                "currentLoss": round(self.current_loss, 6),
                "exitCode": self.exit_code,
                "errorMessage": self.error_message,
            }


def resolve_llamafactory_cli() -> str | None:
    """按优先级探测可用的 llamafactory-cli：优先镜像内置隔离环境，避免被宿主机旧版 /work/venv 依赖污染。"""
    candidates = [
        os.environ.get("LLAMAFACTORY_CLI", "").strip(),
        "/opt/tunedeck-venv/bin/llamafactory-cli",
        "/work/venv/bin/llamafactory-cli",
        shutil.which("llamafactory-cli") or "",
    ]
    for path in candidates:
        if path and os.path.isfile(path) and os.access(path, os.X_OK):
            return path
    return None


def build_dataset_info(dataset_name: str, file_name: str, fmt: str) -> dict[str, Any]:
    """根据数据集格式生成独立的 LLaMA-Factory dataset_info.json 映射。"""
    if fmt == "text":
        return {
            dataset_name: {
                "file_name": file_name,
                "columns": {"prompt": "text"},
            }
        }
    if fmt == "messages":
        return {
            dataset_name: {
                "file_name": file_name,
                "formatting": "sharegpt",
                "columns": {"messages": "messages"},
                "tags": {
                    "role_tag": "role",
                    "content_tag": "content",
                    "user_tag": "user",
                    "assistant_tag": "assistant",
                    "system_tag": "system",
                },
            }
        }
    if fmt == "sharegpt":
        return {
            dataset_name: {
                "file_name": file_name,
                "formatting": "sharegpt",
                "columns": {"messages": "conversations"},
            }
        }
    return {
        dataset_name: {
            "file_name": file_name,
            "formatting": "alpaca",
        }
    }


def normalize_dataset_specs(payload: dict[str, Any]) -> list[dict[str, str]]:
    """兼容单数据集与多数据集联合训练入参，返回标准化的 [{relPath, format}] 列表。"""
    raw_list = payload.get("datasets")
    specs: list[dict[str, str]] = []
    if isinstance(raw_list, list):
        for item in raw_list:
            if not isinstance(item, dict):
                continue
            rel = str(item.get("relPath") or "").strip()
            if not rel:
                continue
            fmt = str(item.get("format") or "messages").strip() or "messages"
            specs.append({"relPath": rel, "format": fmt})
    if not specs:
        single_rel = str(payload.get("datasetRelPath") or "").strip()
        if single_rel:
            specs.append(
                {
                    "relPath": single_rel,
                    "format": str(payload.get("datasetFormat") or "messages").strip() or "messages",
                }
            )
    if not specs:
        raise ValueError("缺少训练数据集路径（datasets 或 datasetRelPath）")
    return specs


def build_multi_dataset_info(job_id: str, staged_items: list[tuple[str, str]]) -> tuple[str, dict[str, Any]]:
    """为多数据集联合训练生成 LLaMA-Factory dataset_info.json 映射与逗号分隔的 dataset 名称串。"""
    if len(staged_items) == 1:
        file_name, fmt = staged_items[0]
        ds_key = f"user_ds_{job_id[:8]}"
        return ds_key, build_dataset_info(ds_key, file_name, fmt)

    merged_info: dict[str, Any] = {}
    keys: list[str] = []
    for idx, (file_name, fmt) in enumerate(staged_items):
        ds_key = f"user_ds_{job_id[:8]}_{idx}"
        keys.append(ds_key)
        merged_info.update(build_dataset_info(ds_key, file_name, fmt))
    return ",".join(keys), merged_info


def find_latest_checkpoint(out_dir: Path) -> Path | None:
    """在任务输出目录中查找最新的有效 HuggingFace checkpoint-* 目录，用于断点续训。"""
    if not out_dir.is_dir():
        return None
    candidates: list[tuple[int, Path]] = []
    for entry in out_dir.iterdir():
        if not entry.is_dir() or not entry.name.startswith("checkpoint-"):
            continue
        suffix = entry.name[len("checkpoint-") :]
        if not suffix.isdigit():
            continue
        # 仅认可已写入完整状态文件的检查点，跳过写到一半崩溃的空目录。
        if not (
            (entry / "trainer_state.json").is_file()
            or (entry / "adapter_config.json").is_file()
            or (entry / "adapter_model.safetensors").is_file()
        ):
            continue
        candidates.append((int(suffix), entry))
    if not candidates:
        return None
    candidates.sort(key=lambda pair: pair[0], reverse=True)
    return candidates[0][1]


def render_train_yaml(
    payload: dict[str, Any],
    dataset_dir: Path,
    dataset_name: str,
    output_dir: Path,
    adapter_path: Path | None = None,
    resume_checkpoint: Path | None = None,
) -> str:
    """生成可读的 LLaMA-Factory YAML 训练配置，不使用外部 PyYAML 依赖。"""
    hp = payload.get("hyperparams") or {}
    quant_bit = int(hp.get("quantizationBit", 4) or 0)
    bf16 = bool(hp.get("bf16", True))
    stage = str(payload.get("stage") or "sft").strip().lower()
    if stage not in ("sft", "pt"):
        stage = "sft"

    lines = [
        f"model_name_or_path: {json.dumps(payload['modelPath'])}",
        "trust_remote_code: true",
        f"stage: {json.dumps(stage)}",
        "do_train: true",
        f"finetuning_type: {json.dumps(payload.get('finetuningType') or 'lora')}",
        "lora_target: all",
        f"lora_rank: {int(hp.get('loraRank', 16))}",
        f"lora_alpha: {int(hp.get('loraAlpha', 32))}",
        f"lora_dropout: {float(hp.get('loraDropout', 0.05))}",
        f"dataset_dir: {json.dumps(str(dataset_dir))}",
        f"dataset: {json.dumps(dataset_name)}",
        f"cutoff_len: {int(hp.get('cutoffLen', 2048))}",
        "overwrite_cache: true",
        "preprocessing_num_workers: 4",
        f"output_dir: {json.dumps(str(output_dir))}",
        "logging_steps: 1",
        "save_steps: 25",
        "save_total_limit: 2",
        "plot_loss: false",
        f"overwrite_output_dir: {'false' if resume_checkpoint is not None else 'true'}",
        f"per_device_train_batch_size: {int(hp.get('perDeviceBatchSize', 1))}",
        f"gradient_accumulation_steps: {int(hp.get('gradientAccumulation', 8))}",
        f"learning_rate: {float(hp.get('learningRate', 1e-4))}",
        f"num_train_epochs: {float(hp.get('numTrainEpochs', 3.0))}",
        "lr_scheduler_type: cosine",
        f"warmup_ratio: {float(hp.get('warmupRatio', 0.1))}",
        f"bf16: {'true' if bf16 else 'false'}",
        f"fp16: {'false' if bf16 else 'true'}",
    ]
    # PT 增量预训练不套用对话模板；但 LLaMA-Factory 在 template 缺省时会调用 parse_template(tokenizer)
    # 尝试渲染 tokenizer.chat_template，Qwen3.5 等严格 Jinja 模板会因缺少 user 消息而报 TemplateError，
    # 因此显式指定内置的 empty 模板（既不注入对话格式，也不改写原始 chat_template / eos_token）。
    if stage == "pt":
        lines.append('template: "empty"')
    else:
        lines.append(f"template: {json.dumps(payload.get('template') or 'qwen3')}")
    # 两阶段接续微调（例如先 PT 灌入代码知识，再基于该 LoRA 继续 SFT）
    if adapter_path is not None:
        lines.append(f"adapter_name_or_path: {json.dumps(str(adapter_path))}")
    # 断点续训：从最近一次 checkpoint 恢复权重、优化器状态与训练步数
    if resume_checkpoint is not None:
        lines.append(f"resume_from_checkpoint: {json.dumps(str(resume_checkpoint))}")
    if quant_bit in (4, 8):
        lines.append(f"quantization_bit: {quant_bit}")
        lines.append("quantization_method: bnb")
    return "\n".join(lines) + "\n"


def parse_progress_line(line: str, state: JobState) -> None:
    """从单行训练日志（支持 \\r 覆盖帧）中提取真实训练 step 与 loss，忽略权重加载与分词进度条。"""
    for seg in line.split("\r"):
        total_match = _TOTAL_STEPS_RE.search(seg)
        if total_match:
            total = int(total_match.group(1))
            if total > 0:
                with state.lock:
                    state.total_steps = total
                    state.current_step = 0
                    state.progress = 0.0
            continue

        step_match = None if _is_non_training_progress_line(seg) else _STEP_RE.search(seg)
        loss_match = _LOSS_RE.search(seg)
        if not step_match and not loss_match:
            continue
        with state.lock:
            if step_match:
                cur = int(step_match.group(1))
                total = int(step_match.group(2))
                if total > 0 and cur <= total:
                    state.current_step = cur
                    state.total_steps = total
                    state.progress = min(99.0, (cur / total) * 100.0)
            if loss_match:
                state.current_loss = float(loss_match.group(1))


class JobManager:
    """维护单卡互斥执行锁与所有任务状态，避免多个训练任务同时抢占同一张 GPU。"""

    def __init__(self, data_dir: str, output_dir: str, work_dir: str) -> None:
        self.data_dir = Path(data_dir).resolve()
        self.output_dir = Path(output_dir).resolve()
        self.work_dir = Path(work_dir).resolve()
        self._lock = threading.Lock()
        self._jobs: dict[str, JobState] = {}
        self._active_job_id: str = ""
        self._active_model_path: str = ""

    @property
    def active_job_id(self) -> str:
        with self._lock:
            return self._active_job_id

    def is_model_in_use(self, model_name: str) -> bool:
        """检查指定底座模型目录名是否正被当前活跃训练任务占用，防止误删。"""
        with self._lock:
            if not self._active_job_id or not self._active_model_path:
                return False
            active = self._jobs.get(self._active_job_id)
            if not active or active.status not in ("queued", "running"):
                return False
            return Path(self._active_model_path).name == model_name

    def start_job(self, payload: dict[str, Any]) -> None:
        cli_bin = resolve_llamafactory_cli()
        if not cli_bin:
            raise RuntimeError(
                "未找到 llamafactory-cli，请确认 trainer 镜像已安装依赖或挂载了包含 /work/venv 的工作卷"
            )

        job_id = str(payload["jobId"])
        dataset_specs = normalize_dataset_specs(payload)
        resolved_datasets: list[tuple[Path, str]] = []
        for spec in dataset_specs:
            dataset_src = _safe_resolve(self.data_dir, spec["relPath"])
            if not dataset_src.is_file():
                raise FileNotFoundError(f"数据集文件不存在: {dataset_src}")
            resolved_datasets.append((dataset_src, spec["format"]))

        out_dir = _safe_resolve(self.output_dir, str(payload["outputRelDir"]))
        log_path = _safe_resolve(self.output_dir, str(payload["logRelPath"]))
        adapter_path: Path | None = None
        resume_rel = str(payload.get("resumeOutputRelDir") or "").strip()
        if resume_rel:
            adapter_path = _safe_resolve(self.output_dir, resume_rel)
            if not (adapter_path / "adapter_config.json").is_file():
                raise FileNotFoundError(f"接续微调来源目录缺少 adapter_config.json: {adapter_path}")
        job_work = self.work_dir / "jobs" / job_id
        ds_stage_dir = job_work / "dataset"

        with self._lock:
            if self._active_job_id:
                active = self._jobs.get(self._active_job_id)
                if active and active.status in ("queued", "running"):
                    raise RuntimeError(f"当前 GPU 正在运行任务 {self._active_job_id}，请等待完成或先停止")
            state = JobState(job_id=job_id, status="running", log_path=log_path)
            self._jobs[job_id] = state
            self._active_job_id = job_id
            self._active_model_path = str(payload.get("modelPath") or "")

        try:
            out_dir.mkdir(parents=True, exist_ok=True)
            log_path.parent.mkdir(parents=True, exist_ok=True)
            ds_stage_dir.mkdir(parents=True, exist_ok=True)

            # 在任务私有暂存目录放置数据集软链（失败则拷贝）与独立 dataset_info.json，支持多数据集零拷贝联合训练。
            staged_items: list[tuple[str, str]] = []
            for idx, (dataset_src, fmt) in enumerate(resolved_datasets):
                staged_name = dataset_src.name if len(resolved_datasets) == 1 else f"{idx:02d}_{dataset_src.name}"
                staged_ds = ds_stage_dir / staged_name
                if staged_ds.exists() or staged_ds.is_symlink():
                    staged_ds.unlink()
                try:
                    staged_ds.symlink_to(dataset_src)
                except OSError:
                    shutil.copy2(dataset_src, staged_ds)
                staged_items.append((staged_ds.name, fmt))

            ds_key, ds_info = build_multi_dataset_info(job_id, staged_items)
            (ds_stage_dir / "dataset_info.json").write_text(
                json.dumps(ds_info, ensure_ascii=False, indent=2),
                encoding="utf-8",
            )

            resume_checkpoint: Path | None = None
            if bool(payload.get("resumeFromCheckpoint")):
                resume_checkpoint = find_latest_checkpoint(out_dir)
                with log_path.open("a", encoding="utf-8", errors="replace") as log_fh:
                    if resume_checkpoint is not None:
                        log_fh.write(f"\n[断点续训] 已定位到检查点 {resume_checkpoint.name}，正在恢复训练…\n")
                    else:
                        log_fh.write("\n[断点续训] 尚未检测到已落盘的 checkpoint，将从头重新开始训练…\n")

            yaml_text = render_train_yaml(
                payload,
                ds_stage_dir,
                ds_key,
                out_dir,
                adapter_path=adapter_path,
                resume_checkpoint=resume_checkpoint,
            )
            cfg_path = job_work / "train.yaml"
            cfg_path.write_text(yaml_text, encoding="utf-8")
            # 同时备份一份配置到用户输出目录，便于后续复现实验。
            (out_dir / "train_config.yaml").write_text(yaml_text, encoding="utf-8")

            env = os.environ.copy()
            env.setdefault("PYTHONUNBUFFERED", "1")
            env.setdefault("FORCE_TORCHRUN", "0")
            # 启用 PyTorch 可扩展显存段，显著缓解 24GB 显卡训练 9B+ 大词表模型时的显存碎片与 OOM。
            env.setdefault("PYTORCH_CUDA_ALLOC_CONF", "expandable_segments:True")
            # 若复用宿主机 /work/venv，把对应 bin 目录置前确保子进程工具链一致。
            cli_dir = str(Path(cli_bin).parent)
            env["PATH"] = f"{cli_dir}:{env.get('PATH', '')}"

            proc = subprocess.Popen(
                [cli_bin, "train", str(cfg_path)],
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                text=True,
                encoding="utf-8",
                errors="replace",
                bufsize=1,
                env=env,
                start_new_session=True,
            )
            with state.lock:
                state.process = proc

            worker = threading.Thread(target=self._watch_process, args=(state,), daemon=True)
            worker.start()
        except Exception as exc:
            with self._lock:
                if self._active_job_id == job_id:
                    self._active_job_id = ""
                    self._active_model_path = ""
            with state.lock:
                state.status = "failed"
                state.error_message = str(exc)
            raise

    def get_status(self, job_id: str) -> dict[str, Any] | None:
        with self._lock:
            state = self._jobs.get(job_id)
        return state.to_dict() if state else None

    def read_logs(self, job_id: str, offset: int) -> dict[str, Any]:
        with self._lock:
            state = self._jobs.get(job_id)
        if not state or not state.log_path or not state.log_path.is_file():
            return {"content": "", "nextOffset": max(0, offset), "eof": True}
        offset = max(0, offset)
        size = state.log_path.stat().st_size
        if offset > size:
            offset = size
        with state.log_path.open("rb") as fh:
            fh.seek(offset)
            chunk = fh.read(256 * 1024)
        next_offset = offset + len(chunk)
        finished = state.status not in ("queued", "running")
        return {
            "content": chunk.decode("utf-8", errors="replace"),
            "nextOffset": next_offset,
            "eof": finished and next_offset >= size,
        }

    def stop_job(self, job_id: str) -> bool:
        with self._lock:
            state = self._jobs.get(job_id)
        if not state:
            return False
        with state.lock:
            state.stop_requested = True
            proc = state.process
        if proc and proc.poll() is None:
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
        return True

    def _watch_process(self, state: JobState) -> None:
        proc = state.process
        assert proc is not None and state.log_path is not None
        tail_lines: list[str] = []
        with state.log_path.open("a", encoding="utf-8", errors="replace") as log_fh:
            if proc.stdout:
                for line in proc.stdout:
                    log_fh.write(line)
                    log_fh.flush()
                    parse_progress_line(line, state)
                    stripped = line.strip()
                    if stripped:
                        tail_lines.append(stripped)
                        if len(tail_lines) > 12:
                            tail_lines.pop(0)
            rc = proc.wait()

        with state.lock:
            state.exit_code = rc
            if state.stop_requested:
                state.status = "cancelled"
                state.error_message = "已由用户手动停止"
            elif rc == 0:
                state.status = "succeeded"
                state.progress = 100.0
            else:
                state.status = "failed"
                state.error_message = " | ".join(tail_lines[-3:]) or f"训练进程异常退出 (exit={rc})"

        with self._lock:
            if self._active_job_id == state.job_id:
                self._active_job_id = ""
                self._active_model_path = ""


def _safe_resolve(root: Path, rel_path: str) -> Path:
    target = (root / rel_path.lstrip("/")).resolve()
    try:
        target.relative_to(root)
    except ValueError as exc:
        raise ValueError(f"非法越界路径: {rel_path}") from exc
    return target
