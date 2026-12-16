"""独立子进程执行器：采用分片流式 safetensors 直融将单/多 LoRA 合并进底座模型，并按需导出 HF 或 Ollama GGUF。

设计要点：
- 不使用 AutoModelForCausalLM 整模加载到 CPU（8B 模型在 merge_and_unload 期间会暴涨至 35GB+ 内存导致宿主机 OOM/假死）；
- 改为逐个读取底座 model-*.safetensors 分片（每片仅约 3~4GB），按层精准叠加 LoRA 低秩增量后立即写盘释放，峰值内存稳定控制在 4~5GB 以内，且 8B 模型融合耗时仅约 20 秒。
"""

from __future__ import annotations

import argparse
import gc
import json
import math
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


def normalize_lora_base_key(raw_key: str) -> tuple[str, str] | None:
    """
    将 PEFT adapter_model.safetensors 中的键名映射到底座权重键名与角色（A/B）。
    例如：base_model.model.model.layers.0.self_attn.q_proj.lora_A.weight
         -> ("model.layers.0.self_attn.q_proj.weight", "A")
    """
    key = raw_key
    for prefix in ("base_model.model.", "base_model."):
        if key.startswith(prefix):
            key = key[len(prefix) :]
            break

    m = re.match(r"^(.*)\.lora_(A|B)(?:\.[^.]+)?\.weight$", key)
    if not m:
        return None
    module_path = m.group(1)
    ab = m.group(2)
    return f"{module_path}.weight", ab


def compute_lora_scaling(adapter_cfg: dict[str, Any]) -> float:
    """按 PEFT 规则计算 LoRA 缩放系数（兼容标准 LoRA 与 rsLoRA）。"""
    rank = float(adapter_cfg.get("r", 8) or 8)
    alpha = float(adapter_cfg.get("lora_alpha", rank) or rank)
    if bool(adapter_cfg.get("use_rslora", False)):
        return alpha / math.sqrt(rank)
    return alpha / rank


def combine_deltas(deltas: list[Any], weights: list[float], method: str, density: float = 0.7) -> Any:
    """
    按指定算法合并单个权重矩阵上的多个 LoRA 增量（支持 single / linear / ties / dare_ties）。
    所有输入均为 float32 Tensor，返回合并后的 float32 Tensor。
    """
    import torch

    if len(deltas) == 1:
        return deltas[0] * float(weights[0])

    comb = method if method in ("linear", "ties", "dare_ties") else "ties"
    if comb == "linear":
        acc = torch.zeros_like(deltas[0])
        for d, w in zip(deltas, weights):
            acc.add_(d, alpha=float(w))
        return acc

    processed: list[torch.Tensor] = []
    for idx, d in enumerate(deltas):
        t = d
        if comb == "dare_ties":
            # 确定性随机剪枝（DARE）并按 1/density 补偿期望幅值，减少多 LoRA 冲突过拟合
            gen = torch.Generator(device=t.device)
            gen.manual_seed(202601 + idx)
            mask = (torch.rand(t.shape, generator=gen, device=t.device) < density).to(t.dtype)
            t = (t * mask) / density
        else:
            # TIES 剪枝：保留绝对值前 density 比例的显著参数增量
            flat_abs = t.abs().reshape(-1)
            k = max(1, int(flat_abs.numel() * (1.0 - density)))
            if k < flat_abs.numel():
                thresh = torch.kthvalue(flat_abs, k).values
                t = torch.where(t.abs() >= thresh, t, torch.zeros_like(t))
        processed.append(t)

    # 选举多数符号（按用户权重加权投票）
    sign_vote = torch.zeros_like(processed[0])
    for t, w in zip(processed, weights):
        sign_vote.add_(t, alpha=float(w))
    elected_sign = torch.sign(sign_vote)

    # Disjoint Merge：仅累加与主流方向一致的分量，消除正负互相抵消
    merged = torch.zeros_like(processed[0])
    weight_sum = torch.zeros_like(processed[0])
    for t, w in zip(processed, weights):
        agree = (torch.sign(t) == elected_sign) & (t != 0)
        merged.add_(torch.where(agree, t * float(w), torch.zeros_like(t)))
        weight_sum.add_(agree.to(t.dtype) * float(w))

    nonzero = weight_sum > 0
    out = torch.zeros_like(merged)
    out[nonzero] = merged[nonzero] / weight_sum[nonzero]
    # 按总权重尺度还原，使单份权重 1.0 + 1.0 的整体强度符合直觉
    total_w = sum(float(w) for w in weights)
    if total_w > 0:
        out.mul_(total_w / len(weights))
    return out


def _load_adapter_pairs(adapter_dir: Path) -> tuple[float, dict[str, dict[str, Any]]]:
    """读取单个 LoRA 适配器的配置与全部 (lora_A, lora_B) 矩阵对（通常仅几十 MB）。"""
    from safetensors.torch import load_file

    cfg_path = adapter_dir / "adapter_config.json"
    if not cfg_path.is_file():
        raise FileNotFoundError(f"缺少 LoRA 配置文件: {cfg_path}")
    adapter_cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
    scaling = compute_lora_scaling(adapter_cfg)

    sf_path = adapter_dir / "adapter_model.safetensors"
    if sf_path.is_file():
        raw_tensors = load_file(str(sf_path), device="cpu")
    else:
        bin_path = adapter_dir / "adapter_model.bin"
        if not bin_path.is_file():
            raise FileNotFoundError(f"未找到 adapter_model.safetensors 或 adapter_model.bin: {adapter_dir}")
        import torch

        raw_tensors = torch.load(str(bin_path), map_location="cpu", weights_only=True)

    pairs: dict[str, dict[str, Any]] = {}
    for raw_key, tensor in raw_tensors.items():
        parsed = normalize_lora_base_key(raw_key)
        if not parsed:
            continue
        base_key, ab = parsed
        pairs.setdefault(base_key, {})[ab] = tensor
    return scaling, pairs


def merge_safetensors_streaming(
    model_path: Path,
    sources: list[dict[str, Any]],
    merge_method: str,
    hf_out_dir: Path,
) -> int:
    """
    分片流式融合底座 safetensors 与 1~N 个 LoRA，峰值内存稳定在单分片体积（~4GB）内。
    返回成功融合叠加的权重层数量。
    """
    import torch
    from safetensors.torch import load_file, save_file

    hf_out_dir.mkdir(parents=True, exist_ok=True)
    emit_progress(6, "读取 LoRA 适配器权重", f"共 {len(sources)} 个来源")

    loaded_adapters: list[tuple[float, float, dict[str, dict[str, Any]]]] = []
    all_target_keys: set[str] = set()
    for src in sources:
        adapter_dir = Path(str(src["adapterPath"]))
        scaling, pairs = _load_adapter_pairs(adapter_dir)
        weight = float(src.get("weight", 1.0))
        loaded_adapters.append((scaling, weight, pairs))
        all_target_keys.update(pairs.keys())

    if not all_target_keys:
        raise ValueError("所选 LoRA 目录中未解析到任何有效的 lora_A/lora_B 权重")

    # 拷贝底座目录中的配置文件、分词器与索引清单（跳过权重文件本身与隐藏目录）
    shard_files: list[Path] = []
    for entry in sorted(model_path.iterdir()):
        if entry.name.startswith("."):
            continue
        if entry.is_file() and entry.suffix == ".safetensors":
            shard_files.append(entry)
        elif entry.is_file() and entry.suffix not in (".bin", ".pt", ".pth"):
            shutil.copy2(entry, hf_out_dir / entry.name)

    if not shard_files:
        raise FileNotFoundError(f"底座模型目录中未找到 .safetensors 分片文件: {model_path}")

    emit_progress(14, f"开始分片流式融合（共 {len(shard_files)} 个分片）", f"method={merge_method}")
    merged_layers = 0
    total_shards = len(shard_files)

    for idx, shard_path in enumerate(shard_files, start=1):
        pct = 14.0 + (idx - 1) / total_shards * 44.0
        emit_progress(pct, f"融合分片 {idx}/{total_shards}", shard_path.name)

        shard_tensors = load_file(str(shard_path), device="cpu")
        for key in list(shard_tensors.keys()):
            if key not in all_target_keys:
                continue
            deltas: list[torch.Tensor] = []
            weights: list[float] = []
            for scaling, weight, pairs in loaded_adapters:
                ab = pairs.get(key)
                if not ab or "A" not in ab or "B" not in ab:
                    continue
                delta = torch.matmul(ab["B"].float(), ab["A"].float())
                delta.mul_(scaling)
                deltas.append(delta)
                weights.append(weight)

            if not deltas:
                continue
            combined = combine_deltas(deltas, weights, merge_method)
            base_tensor = shard_tensors[key]
            orig_dtype = base_tensor.dtype
            updated = base_tensor.float()
            updated.add_(combined)
            shard_tensors[key] = updated.to(orig_dtype)
            merged_layers += 1
            del deltas, combined, updated, base_tensor

        save_file(shard_tensors, str(hf_out_dir / shard_path.name), metadata={"format": "pt"})
        del shard_tensors
        gc.collect()

    del loaded_adapters
    gc.collect()
    emit_progress(60, f"融合写盘完成（共叠加 {merged_layers} 层权重）", str(hf_out_dir))
    return merged_layers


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

    # 限制量化线程数（最多占一半核心且上限 4），避免 CPU 满载拖慢宿主机的 Docker/Web 响应
    nthreads = str(max(2, min(4, (os.cpu_count() or 4) // 2)))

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
            emit_progress(72, "转换中间 F16 GGUF（流式低内存）", f16_tmp.name)
            _run_cmd(
                [sys.executable, str(convert_script), str(hf_dir), "--outtype", "f16", "--outfile", str(f16_tmp)],
                env=env,
            )
            emit_progress(86, f"执行 {quant.upper()} 量化压缩（{nthreads} 线程）", final_name)
            _run_cmd([str(quantize_bin), str(f16_tmp), str(final_path), quant.upper(), nthreads], env=env)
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
    # 主动降低子进程 CPU 调度优先级，避免融合与量化争抢宿主机核心服务资源
    if hasattr(os, "nice"):
        try:
            os.nice(10)
        except OSError:
            pass

    parser = argparse.ArgumentParser(description="TuneDeck LoRA 模型融合与导出子进程")
    parser.add_argument("--config", required=True, help="JSON 配置文件路径")
    args = parser.parse_args()

    cfg = json.loads(Path(args.config).read_text(encoding="utf-8"))
    out_dir = Path(str(cfg["outputDir"])).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)

    model_path = Path(str(cfg["modelPath"])).resolve()
    sources: list[dict[str, Any]] = cfg["sources"]
    merge_method = str(cfg.get("mergeMethod") or "linear").lower()
    export_format = str(cfg.get("exportFormat") or "gguf").lower()
    keep_hf = bool(cfg.get("keepMergedHf", False))

    if export_format == "hf":
        hf_dir = out_dir / "merged_hf"
        merge_safetensors_streaming(model_path, sources, merge_method, hf_dir)
        artifact_rel = "merged_hf"
    else:
        hf_dir = out_dir / ("merged_hf" if keep_hf else ".tmp_merged_hf")
        try:
            merge_safetensors_streaming(model_path, sources, merge_method, hf_dir)
            artifact_rel = _convert_to_gguf(cfg, hf_dir, out_dir)
        finally:
            if not keep_hf and hf_dir.exists():
                emit_progress(98, "清理中间 HuggingFace 权重释放磁盘")
                shutil.rmtree(hf_dir, ignore_errors=True)

    # 写入元数据清单，便于定位导出主产物和追溯来源。
    manifest = {
        "name": cfg.get("name"),
        "modelName": cfg.get("modelName"),
        "mergeMethod": merge_method,
        "exportFormat": export_format,
        "quantization": cfg.get("quantization") or "",
        "artifactRel": artifact_rel,
        "sources": [
            {"jobId": s.get("jobId"), "jobName": s.get("jobName"), "weight": s.get("weight")}
            for s in sources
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
