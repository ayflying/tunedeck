"""微调效果对比推理引擎：单份 4-bit 底座 + 动态 LoRA 开关，低显存零重载对比训前与训后回复。"""

from __future__ import annotations

import gc
import os
import threading
import time
from pathlib import Path
from typing import Any

from compare_stream import CompareStreamer, Emit


class CompareEngine:
    """
    在单张 24GB 显卡上缓存一份量化底座模型，通过 PEFT disable_adapter() 在毫秒内切换
    「原始底座」与「挂载本次 LoRA」两次推理，总显存约 6~7GB，无需加载双份模型。
    """

    def __init__(self, output_dir: str, idle_unload_seconds: int = 600) -> None:
        self.output_dir = Path(output_dir).resolve()
        self.idle_unload_seconds = idle_unload_seconds
        self._lock = threading.Lock()
        self._busy = False
        self._model_path = ""
        self._adapter_path = ""
        self._job_id = ""
        self._tokenizer: Any = None
        self._model: Any = None
        self._last_used_at = 0.0

        watcher = threading.Thread(target=self._idle_loop, daemon=True)
        watcher.start()

    def status(self) -> dict[str, Any]:
        with self._lock:
            return {
                "loaded": self._model is not None,
                "busy": self._busy,
                "modelPath": self._model_path,
                "jobId": self._job_id,
                "idleSeconds": int(time.time() - self._last_used_at) if self._model is not None else 0,
            }

    def unload(self) -> bool:
        """彻底卸载对比模型并回收 CUDA 显存（启动训练前也会自动调用）。"""
        with self._lock:
            if self._busy:
                raise RuntimeError("当前正在执行对比推理，请稍候再释放显存")
            had = self._model is not None
            self._release_locked()
            return had

    def run_compare(self, payload: dict[str, Any], is_training_active: bool, emit: Emit | None = None) -> dict[str, Any]:
        if is_training_active:
            raise RuntimeError("当前 GPU 正在执行训练任务，请等待训练结束或先停止训练再进行对比")

        model_path = str(payload.get("modelPath") or "").strip()
        adapter_rel = str(payload.get("adapterRelDir") or "").strip()
        job_id = str(payload.get("jobId") or "").strip()
        prompt = str(payload.get("prompt") or "").strip()
        system_prompt = str(payload.get("systemPrompt") or "").strip()
        base_history = normalize_compare_history(payload.get("baseHistory"))
        tuned_history = normalize_compare_history(payload.get("tunedHistory"))
        mode = str(payload.get("mode") or "compare").strip().lower()
        max_new_tokens = max(16, min(2048, int(payload.get("maxNewTokens", 512) or 512)))
        max_context_tokens = max(1024, min(24576, int(payload.get("maxContextTokens", 12288) or 12288)))
        temperature = max(0.0, min(2.0, float(payload.get("temperature", 0.7))))
        top_p = max(0.1, min(1.0, float(payload.get("topP", 0.9))))
        repeat_penalty = max(1.0, min(1.5, float(payload.get("repeatPenalty", 1.15))))
        enable_thinking = bool(payload.get("enableThinking", False))

        if not model_path or not os.path.isdir(model_path):
            raise FileNotFoundError(f"底座模型目录不存在: {model_path}")
        if not prompt:
            raise ValueError("请输入测试提示词")

        adapter_dir = _safe_resolve_dir(self.output_dir, adapter_rel)
        if not (adapter_dir / "adapter_config.json").is_file():
            raise FileNotFoundError(f"未找到 LoRA 适配器配置文件: {adapter_dir}")

        with self._lock:
            if self._busy:
                raise RuntimeError("已有对比请求正在生成中，请等待本轮完成")
            self._busy = True

        try:
            self._ensure_loaded(model_path, str(adapter_dir), job_id)
            gen_kwargs = {
                "prompt": prompt,
                "system_prompt": system_prompt,
                "max_new_tokens": max_new_tokens,
                "max_context_tokens": max_context_tokens,
                "temperature": temperature,
                "top_p": top_p,
                "repeat_penalty": repeat_penalty,
                "enable_thinking": enable_thinking,
                "emit": emit,
            }

            result: dict[str, Any] = {
                "jobId": job_id,
                "modelPath": model_path,
                "mode": mode,
                "base": None,
                "tuned": None,
            }

            if mode in ("compare", "base"):
                result["base"] = self._generate(use_adapter=False, history=base_history, **gen_kwargs)
            if mode in ("compare", "tuned"):
                result["tuned"] = self._generate(use_adapter=True, history=tuned_history, **gen_kwargs)

            with self._lock:
                self._last_used_at = time.time()
            return result
        finally:
            with self._lock:
                self._busy = False

    def _ensure_loaded(self, model_path: str, adapter_path: str, job_id: str) -> None:
        with self._lock:
            if (
                self._model is not None
                and self._model_path == model_path
                and self._adapter_path == adapter_path
            ):
                self._last_used_at = time.time()
                return
            # 切换底座或切换 LoRA 时先干净释放旧对象，避免显存碎片累积。
            self._release_locked()

        import torch
        from peft import PeftModel
        from transformers import AutoModelForCausalLM, AutoTokenizer, BitsAndBytesConfig

        tokenizer = AutoTokenizer.from_pretrained(model_path, trust_remote_code=True)
        if tokenizer.pad_token is None and tokenizer.eos_token is not None:
            tokenizer.pad_token = tokenizer.eos_token

        bnb_cfg = BitsAndBytesConfig(
            load_in_4bit=True,
            bnb_4bit_quant_type="nf4",
            bnb_4bit_compute_dtype=torch.bfloat16,
            bnb_4bit_use_double_quant=True,
        )
        base_kwargs: dict[str, Any] = {
            "quantization_config": bnb_cfg,
            "device_map": "auto",
            "torch_dtype": torch.bfloat16,
            "trust_remote_code": True,
        }
        try:
            base_model = AutoModelForCausalLM.from_pretrained(model_path, **base_kwargs)
        except ValueError:
            # 兼容 Qwen3.5 等原生多模态条件生成架构（Qwen3_5ForConditionalGeneration）
            from transformers import AutoModelForImageTextToText

            base_model = AutoModelForImageTextToText.from_pretrained(model_path, **base_kwargs)
        peft_model = PeftModel.from_pretrained(base_model, adapter_path)
        peft_model.eval()

        with self._lock:
            self._tokenizer = tokenizer
            self._model = peft_model
            self._model_path = model_path
            self._adapter_path = adapter_path
            self._job_id = job_id
            self._last_used_at = time.time()

    def _generate(
        self,
        *,
        use_adapter: bool,
        prompt: str,
        system_prompt: str,
        history: list[dict[str, str]],
        max_new_tokens: int,
        max_context_tokens: int,
        temperature: float,
        top_p: float,
        repeat_penalty: float,
        enable_thinking: bool,
        emit: Emit | None = None,
    ) -> dict[str, Any]:
        import torch

        tokenizer = self._tokenizer
        model = self._model
        input_text, kept_history = fit_compare_prompt_to_budget(
            tokenizer=tokenizer,
            prompt=prompt,
            system_prompt=system_prompt,
            history=history,
            enable_thinking=enable_thinking,
            max_context_tokens=max_context_tokens,
        )
        inputs = tokenizer(input_text, return_tensors="pt").to(model.device)
        input_len = int(inputs["input_ids"].shape[-1])

        gen_params: dict[str, Any] = {
            "max_new_tokens": max_new_tokens,
            "repetition_penalty": repeat_penalty,
            "pad_token_id": tokenizer.pad_token_id or tokenizer.eos_token_id,
        }
        if temperature > 0:
            gen_params["do_sample"] = True
            gen_params["temperature"] = temperature
            gen_params["top_p"] = top_p
        else:
            gen_params["do_sample"] = False

        streamer = None
        if emit is not None:
            streamer = CompareStreamer(tokenizer, input_text, "tuned" if use_adapter else "base", emit)
            gen_params["streamer"] = streamer

        t0 = time.perf_counter()
        with torch.inference_mode():
            if use_adapter:
                output_ids = model.generate(**inputs, **gen_params)
            else:
                with model.disable_adapter():
                    output_ids = model.generate(**inputs, **gen_params)
        elapsed = max(0.001, time.perf_counter() - t0)

        new_ids = output_ids[0][input_len:]
        out_tokens = int(len(new_ids))
        fields = streamer.fields if streamer else {"reply": tokenizer.decode(new_ids, skip_special_tokens=True).strip()}
        return {
            **fields,
            "promptTokens": input_len,
            "historyMessages": kept_history,
            "tokens": out_tokens,
            "durationMs": int(elapsed * 1000),
            "tokensPerSec": round(out_tokens / elapsed, 1),
        }

    def _release_locked(self) -> None:
        self._model = None
        self._tokenizer = None
        self._model_path = ""
        self._adapter_path = ""
        self._job_id = ""
        self._last_used_at = 0.0
        gc.collect()
        try:
            import torch

            if torch.cuda.is_available():
                torch.cuda.empty_cache()
        except Exception:
            pass

    def _idle_loop(self) -> None:
        while True:
            time.sleep(30)
            with self._lock:
                if (
                    self._model is not None
                    and not self._busy
                    and self.idle_unload_seconds > 0
                    and (time.time() - self._last_used_at) >= self.idle_unload_seconds
                ):
                    self._release_locked()


def normalize_compare_history(raw: Any, max_messages: int = 40) -> list[dict[str, str]]:
    """清洗多轮历史消息，仅保留合法的 user/assistant 消息并截取最近 N 条。"""
    if not isinstance(raw, list):
        return []
    cleaned: list[dict[str, str]] = []
    for item in raw:
        if not isinstance(item, dict):
            continue
        role = str(item.get("role") or "").strip().lower()
        content = str(item.get("content") or "").strip()
        if role in ("user", "assistant") and content:
            cleaned.append({"role": role, "content": content})
    if len(cleaned) > max_messages:
        cleaned = cleaned[-max_messages:]
    return cleaned


def format_compare_prompt(
    tokenizer: Any,
    prompt: str,
    system_prompt: str,
    enable_thinking: bool,
    history: list[dict[str, str]] | None = None,
) -> str:
    """优先使用模型自带 chat_template 构造单轮或多轮对话输入，并兼容 Qwen3 的 enable_thinking 参数。"""
    messages: list[dict[str, str]] = []
    if system_prompt:
        messages.append({"role": "system", "content": system_prompt})
    if history:
        messages.extend(history)
    messages.append({"role": "user", "content": prompt})

    apply_fn = getattr(tokenizer, "apply_chat_template", None)
    if callable(apply_fn):
        try:
            return str(
                apply_fn(
                    messages,
                    tokenize=False,
                    add_generation_prompt=True,
                    enable_thinking=enable_thinking,
                )
            )
        except TypeError:
            try:
                return str(apply_fn(messages, tokenize=False, add_generation_prompt=True))
            except Exception:
                pass
        except Exception:
            pass
    parts: list[str] = []
    if system_prompt:
        parts.append(f"System: {system_prompt}")
    for msg in history or []:
        tag = "User" if msg["role"] == "user" else "Assistant"
        parts.append(f"{tag}: {msg['content']}")
    parts.append(f"User: {prompt}")
    parts.append("Assistant:")
    return "\n\n".join(parts)


def fit_compare_prompt_to_budget(
    *,
    tokenizer: Any,
    prompt: str,
    system_prompt: str,
    history: list[dict[str, str]],
    enable_thinking: bool,
    max_context_tokens: int,
) -> tuple[str, int]:
    """
    在多轮长对话超过上下文预算时，自动从最早的历史轮次开始平滑裁剪，
    始终保留 system_prompt 与当前轮 prompt，避免长对话触发单卡 KV Cache OOM。
    """
    trimmed = list(history)
    encode_fn = getattr(tokenizer, "encode", None)
    while True:
        text = format_compare_prompt(tokenizer, prompt, system_prompt, enable_thinking, trimmed)
        if not trimmed or not callable(encode_fn):
            return text, len(trimmed)
        try:
            tok_len = len(encode_fn(text, add_special_tokens=False))
        except TypeError:
            tok_len = len(encode_fn(text))
        if tok_len <= max_context_tokens:
            return text, len(trimmed)
        # 优先成对丢弃最早的一轮（user + assistant），保持对话角色交替合法
        drop_n = 2 if len(trimmed) >= 2 else 1
        trimmed = trimmed[drop_n:]


def _safe_resolve_dir(root: Path, rel_path: str) -> Path:
    target = (root / rel_path.lstrip("/")).resolve()
    try:
        target.relative_to(root)
    except ValueError as exc:
        raise ValueError(f"非法越界路径: {rel_path}") from exc
    return target
