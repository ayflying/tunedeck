"""模型融合导出工具单测：校验文件名清洗、Modelfile 渲染与结构化进度解析。"""

from __future__ import annotations

import unittest

from export_manager import parse_export_progress_line
from export_runner import render_ollama_modelfile, slugify_filename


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
