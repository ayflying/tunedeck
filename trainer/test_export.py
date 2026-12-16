"""模型融合导出工具单测：校验文件名清洗、Modelfile 渲染、LoRA 键映射与进度解析。"""

from __future__ import annotations

import math
import unittest

from export_manager import parse_export_progress_line
from export_runner import (
    compute_lora_scaling,
    normalize_lora_base_key,
    render_ollama_modelfile,
    slugify_filename,
)


class TestExportHelpers(unittest.TestCase):
    def test_slugify_filename(self) -> None:
        self.assertEqual(slugify_filename("小说续写 v1 / 测试"), "v1")
        self.assertEqual(slugify_filename("qwen3-story_v2.0"), "qwen3-story_v2.0")
        self.assertEqual(slugify_filename("中文名称"), "tunedeck-merged")

    def test_render_ollama_modelfile(self) -> None:
        content = render_ollama_modelfile("my-model-q4_k_m.gguf", "保持克制叙事风格")
        self.assertIn("FROM ./my-model-q4_k_m.gguf", content)
        self.assertIn("PARAMETER repeat_penalty 1.15", content)
        self.assertIn('SYSTEM """保持克制叙事风格"""', content)

    def test_normalize_lora_base_key_and_scaling(self) -> None:
        self.assertEqual(
            normalize_lora_base_key("base_model.model.model.layers.0.self_attn.q_proj.lora_A.weight"),
            ("model.layers.0.self_attn.q_proj.weight", "A"),
        )
        self.assertEqual(
            normalize_lora_base_key("base_model.model.model.layers.2.mlp.up_proj.lora_B.default.weight"),
            ("model.layers.2.mlp.up_proj.weight", "B"),
        )
        self.assertIsNone(normalize_lora_base_key("base_model.model.model.norm.weight"))

        self.assertAlmostEqual(compute_lora_scaling({"r": 8, "lora_alpha": 16}), 2.0)
        self.assertAlmostEqual(
            compute_lora_scaling({"r": 16, "lora_alpha": 32, "use_rslora": True}),
            32.0 / math.sqrt(16),
        )

    def test_parse_export_progress_line(self) -> None:
        pct, stage, artifact = parse_export_progress_line(
            "[EXPORT_PROGRESS] pct=86.0 stage=执行 Q4_K_M 量化压缩 | my-q4_k_m.gguf"
        )
        self.assertEqual(pct, 86.0)
        self.assertEqual(stage, "执行 Q4_K_M 量化压缩")
        self.assertIsNone(artifact)

        pct2, stage2, artifact2 = parse_export_progress_line(
            "[EXPORT_PROGRESS] pct=100.0 stage=融合导出完成 | artifact=story-q4_k_m.gguf"
        )
        self.assertEqual(pct2, 100.0)
        self.assertEqual(stage2, "融合导出完成")
        self.assertEqual(artifact2, "story-q4_k_m.gguf")


if __name__ == "__main__":
    unittest.main()
