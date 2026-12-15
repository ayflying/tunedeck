"""独立子进程执行器：将单/多 LoRA 权重融合进底座模型，并按需导出为 HuggingFace safetensors 或 Ollama GGUF。"""

from __future__ import annotations

import argparse
import gc
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any

LLAMA_CPP_DIR = Path(os.environ.get("TUNEDECK_LLAMA_CPP_DIR", "/opt/llama-cpp"))
VALID_MERGE_METHODS = ("single", "linear", "ties", "dare_ties")
VALID_FORMATS = ("hf", "gguf")
VALID_QUANTS = ("f16", "q8_0", "q5_k_m", "q4_k_m")


def emit_progress(pct: float, stage: str, extra: str = "") -> None:
    """输出结构化进度行，供 export_manager 实时解析并同步给前端进度条。"""
    clamped = max(0.0, min(100.0, pct))
    msg = f"[EXPORT_PROGRESS] pct={clamped:.1f} stage={stage}"
    if extra:
        msg = f"{msg} | {extra}"
    print(msg, flush=True)


def slugify_filename(name: str) -> str:
    """将用户输入的导出名转换为安全、干净的文件名/Ollama 模型名前缀。"""
    cleaned = re.sub(r"[^A-Za-z0-9._-]+", "-", name.strip()).strip("-._")
    return cleaned[:80] or "tunedeck-merged"


def render_ollama_modelfile(gguf_filename: str, system_prompt: str = "") -> str:
    """生成开箱即用的 Ollama Modelfile，包含防复读与合理上下文默认参数。"""
    lines = [
        f"FROM ./{gguf_filename}",
        "",
        "PARAMETER temperature 0.7",
        "PARAMETER top_p 0.9",
        "PARAMETER repeat_penalty 1.15",
        "PARAMETER num_ctx 8192",
    ]
    if system_prompt.strip():
        escaped = system_prompt.strip().replace('"""', '\\"\\"\\"')
        lines.extend(["", f'SYSTEM """{escaped}"""'])
    lines.append("")
    return "\n".join(lines)


def _merge_adapters_to_hf(cfg: dict[str, Any], hf_out_dir: Path) -> None:
    import torch
    from peft import PeftModel
    from transformers import AutoModelForCausalLM, AutoTokenizer

    model_path = str(cfg["modelPath"])
    sources: list[dict[str, Any]] = cfg["sources"]
    merge_method = str(cfg.get("mergeMethod") or "linear").lower()

    emit_progress(8, "加载底座模型与分词器", model_path)
    tokenizer = AutoTokenizer.from_pretrained(model_path, trust_remote_code=True)
    # 合并阶段固定在 CPU + BF16 下执行：不占 GPU 显存、无 OOM 风险，兼容 8B~32B 底座。
    base_model = AutoModelForCausalLM.from_pretrained(
        model_path,
        torch_dtype=torch.bfloat16,
        device_map="cpu",
        low_cpu_mem_usage=True,
        trust_remote_code=True,
    )

    emit_progress(25, f"挂载 {len(sources)} 个 LoRA 适配器", f"method={merge_method}")
    first = sources[0]
    first_weight = float(first.get("weight", 1.0))
    peft_model = PeftModel.from_pretrained(base_model, str(first["adapterPath"]), adapter_name="a0")

    if len(sources) == 1 and abs(first_weight - 1.0) < 1e-6:
        emit_progress(40, "执行单 LoRA 无损融合")
        merged_model = peft_model.merge_and_unload()
    else:
        adapter_names = ["a0"]
        weights = [first_weight]
        for idx, src in enumerate(sources[1:], start=1):
            name = f"a{idx}"
            peft_model.load_adapter(str(src["adapterPath"]), adapter_name=name)
            adapter_names.append(name)
            weights.append(float(src.get("weight", 1.0)))

        comb = merge_method if merge_method in ("linear", "ties", "dare_ties") else "linear"
        emit_progress(40, f"执行加权融合（{comb}）", f"weights={weights}")
        add_kwargs: dict[str, Any] = {
            "adapters": adapter_names,
            "weights": weights,
            "adapter_name": "merged",
            "combination_type": comb,
        }
        if comb in ("ties", "dare_ties"):
            add_kwargs["density"] = 0.7
        peft_model.add_weighted_adapter(**add_kwargs)
        peft_model.set_adapter("merged")
        merged_model = peft_model.merge_and_unload()

    hf_out_dir.mkdir(parents=True, exist_ok=True)
    emit_progress(58, "保存融合后的 safetensors 权重", str(hf_out_dir))
    merged_model.save_pretrained(str(hf_out_dir), safe_serialization=True, max_shard_size="4GB")
    tokenizer.save_pretrained(str(hf_out_dir))

    # 主动释放大权重内存，为后续 GGUF 转换腾出充足系统内存。
    del merged_model
    del peft_model
    del base_model
    gc.collect()


def _run_cmd(cmd: list[str], env: dict[str, str] | None = None) -> None:
    print(f"[EXPORT_CMD] {' '.join(cmd)}", flush=True)
    proc = subprocess.Popen(
        cmd,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        text=True,
        encoding="utf-8",
        errors="replace",
        env=env,
    )
    assert proc.stdout is not None
    for line in proc.stdout:
        print(line.rstrip("\r\n"), flush=True)
    code = proc.wait()
    if code != 0:
        raise RuntimeError(f"子命令执行失败 (exit={code}): {cmd[0]}")


def _convert_to_gguf(cfg: dict[str, Any], hf_dir: Path, out_dir: Path) -> str:
    convert_script = LLAMA_CPP_DIR / "convert_hf_to_gguf.py"
    quantize_bin = LLAMA_CPP_DIR / "llama-quantize"
    if not convert_script.is_file():
        raise FileNotFoundError(f"缺少 GGUF 转换脚本: {convert_script}")

    quant = str(cfg.get("quantization") or "q4_k_m").lower()
    if quant not in VALID_QUANTS:
        quant = "q4_k_m"
    slug = slugify_filename(str(cfg.get("name") or "tunedeck-merged"))
    final_name = f"{slug}-{quant}.gguf"
    final_path = out_dir / final_name

    env = os.environ.copy()
    ld_parts = [str(LLAMA_CPP_DIR), "/opt/conda/lib"]
    if env.get("LD_LIBRARY_PATH"):
        ld_parts.append(env["LD_LIBRARY_PATH"])
    env["LD_LIBRARY_PATH"] = ":".join(ld_parts)
    py_path = env.get("PYTHONPATH", "")
    env["PYTHONPATH"] = f"{LLAMA_CPP_DIR}:{py_path}" if py_path else str(LLAMA_CPP_DIR)

    if quant in ("f16", "q8_0"):
        emit_progress(75, f"转换 HuggingFace 权重为 {quant.upper()} GGUF", final_name)
        _run_cmd(
            [sys.executable, str(convert_script), str(hf_dir), "--outtype", quant, "--outfile", str(final_path)],
            env=env,
        )
    else:
        if not quantize_bin.is_file():
            raise FileNotFoundError(f"缺少 GGUF 量化程序: {quantize_bin}")
        f16_tmp = out_dir / f".{slug}-f16-tmp.gguf"
        try:
            emit_progress(72, "转换中间 F16 GGUF（用于后续量化）", f16_tmp.name)
            _run_cmd(
                [sys.executable, str(convert_script), str(hf_dir), "--outtype", "f16", "--outfile", str(f16_tmp)],
                env=env,
            )
            emit_progress(86, f"执行 {quant.upper()} 量化压缩", final_name)
            _run_cmd([str(quantize_bin), str(f16_tmp), str(final_path), quant.upper()], env=env)
        finally:
            if f16_tmp.exists():
                f16_tmp.unlink()

    emit_progress(96, "生成 Ollama Modelfile 与使用说明")
    modelfile_text = render_ollama_modelfile(final_name)
    (out_dir / "Modelfile").write_text(modelfile_text, encoding="utf-8")
    ollama_tag = slug.lower()
    readme = (
        f"# Ollama 导入指引\n\n"
        f"1. 进入导出产物目录后执行：\n"
        f"   ollama create {ollama_tag} -f Modelfile\n\n"
        f"2. 运行测试：\n"
        f"   ollama run {ollama_tag}\n"
    )
    (out_dir / "README_OLLAMA.txt").write_text(readme, encoding="utf-8")
    return final_name


def main() -> int:
    parser = argparse.ArgumentParser(description="TuneDeck LoRA 模型融合与导出子进程")
    parser.add_argument("--config", required=True, help="JSON 配置文件路径")
    args = parser.parse_args()

    cfg = json.loads(Path(args.config).read_text(encoding="utf-8"))
    out_dir = Path(str(cfg["outputDir"])).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)

    export_format = str(cfg.get("exportFormat") or "gguf").lower()
    keep_hf = bool(cfg.get("keepMergedHf", False))

    if export_format == "hf":
        hf_dir = out_dir / "merged_hf"
        _merge_adapters_to_hf(cfg, hf_dir)
        artifact_rel = "merged_hf"
    else:
        hf_dir = out_dir / ("merged_hf" if keep_hf else ".tmp_merged_hf")
        try:
            _merge_adapters_to_hf(cfg, hf_dir)
            artifact_rel = _convert_to_gguf(cfg, hf_dir, out_dir)
        finally:
            if not keep_hf and hf_dir.exists():
                emit_progress(98, "清理中间 HuggingFace 权重释放磁盘")
                shutil.rmtree(hf_dir, ignore_errors=True)

    # 写入元数据清单，便于定位导出主产物和追溯来源。
    manifest = {
        "name": cfg.get("name"),
        "modelName": cfg.get("modelName"),
        "mergeMethod": cfg.get("mergeMethod"),
        "exportFormat": export_format,
        "quantization": cfg.get("quantization") or "",
        "artifactRel": artifact_rel,
        "sources": [
            {"jobId": s.get("jobId"), "jobName": s.get("jobName"), "weight": s.get("weight")}
            for s in cfg.get("sources", [])
        ],
    }
    (out_dir / "export_manifest.json").write_text(
        json.dumps(manifest, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )
    emit_progress(100, "融合导出完成", f"artifact={artifact_rel}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
