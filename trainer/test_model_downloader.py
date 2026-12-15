"""底座模型下载与删除管理器单元测试（纯本地模拟，不依赖外网与 GPU）。"""

from __future__ import annotations

import os
import shutil
import sys
import tempfile
import time
import unittest
from pathlib import Path

from model_downloader import (
    STAGING_DIR_NAME,
    ModelDownloadManager,
    validate_download_request,
)


def _test_python() -> str:
    if sys.executable and os.path.isfile(sys.executable):
        return sys.executable
    return shutil.which("python3") or shutil.which("python") or sys.executable


class TestModelDownloader(unittest.TestCase):
    def test_validate_download_request(self) -> None:
        repo, source, local_name, rev = validate_download_request("Qwen/Qwen3-8B", "modelscope", "", "main")
        self.assertEqual((repo, source, local_name, rev), ("Qwen/Qwen3-8B", "modelscope", "Qwen3-8B", "main"))

        bad_cases = [
            ("../evil/model", "modelscope", "", ""),
            ("only-one-segment", "modelscope", "", ""),
            ("Qwen/Qwen3-8B", "unknown", "", ""),
            ("Qwen/Qwen3-8B", "hf-mirror", ".hidden", ""),
            ("Qwen/Qwen3-8B", "hf-mirror", "../escape", ""),
            ("Qwen/Qwen3-8B", "huggingface", "ok", "bad..rev"),
        ]
        for repo_id, src, name, revision in bad_cases:
            with self.assertRaises(ValueError):
                validate_download_request(repo_id, src, name, revision)

    def test_atomic_download_and_duplicate_guard(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            models_dir = root / "models"
            work_dir = root / "work"
            fake_runner = root / "fake_runner.py"
            fake_runner.write_text(
                "\n".join(
                    [
                        "import argparse, os, pathlib",
                        "p = argparse.ArgumentParser()",
                        "p.add_argument('--source')",
                        "p.add_argument('--repo-id')",
                        "p.add_argument('--local-dir')",
                        "p.add_argument('--revision', default='')",
                        "args = p.parse_args()",
                        "d = pathlib.Path(args.local_dir)",
                        "d.mkdir(parents=True, exist_ok=True)",
                        "print('Downloading 50%', flush=True)",
                        "(d / '.cache').mkdir(exist_ok=True)",
                        "(d / '.cache' / 'tmp.bin').write_bytes(b'123')",
                        "(d / 'config.json').write_text('{\"model_type\":\"qwen3\"}', encoding='utf-8')",
                        "(d / 'model.safetensors').write_bytes(b'x' * 2048)",
                        "assert os.environ.get('TUNEDECK_DOWNLOAD_TOKEN') == 'secret-tok'",
                        "print('Done 100%', flush=True)",
                    ]
                ),
                encoding="utf-8",
            )

            mgr = ModelDownloadManager(
                models_dir=str(models_dir),
                work_dir=str(work_dir),
                runner_script=fake_runner,
                python_resolver=_test_python,
            )

            task = mgr.start_download(
                {
                    "repoId": "Qwen/Qwen3-8B",
                    "source": "modelscope",
                    "token": "secret-tok",
                }
            )
            task_id = task["id"]

            deadline = time.time() + 10
            latest = task
            while time.time() < deadline:
                latest = mgr.get_task(task_id) or latest
                if latest["status"] not in ("queued", "downloading"):
                    break
                time.sleep(0.05)

            self.assertEqual(latest["status"], "succeeded", msg=latest)
            self.assertEqual(latest["progress"], 100.0)
            self.assertGreaterEqual(latest["downloadedBytes"], 2048)

            final_dir = models_dir / "Qwen3-8B"
            self.assertTrue((final_dir / "config.json").is_file())
            self.assertFalse((final_dir / ".cache").exists())
            self.assertFalse((models_dir / STAGING_DIR_NAME / "Qwen3-8B").exists())

            logs = mgr.read_logs(task_id, 0)
            self.assertIn("Downloading 50%", logs["content"])
            self.assertTrue(logs["eof"])

            # 同名模型已存在时应拒绝重复下载
            with self.assertRaises(ValueError):
                mgr.start_download({"repoId": "Qwen/Qwen3-8B", "source": "modelscope"})

    def test_missing_config_json_rejected_from_final_dir(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            models_dir = root / "models"
            work_dir = root / "work"
            fake_runner = root / "fake_gguf_runner.py"
            fake_runner.write_text(
                "\n".join(
                    [
                        "import argparse, pathlib",
                        "p = argparse.ArgumentParser()",
                        "p.add_argument('--source')",
                        "p.add_argument('--repo-id')",
                        "p.add_argument('--local-dir')",
                        "p.add_argument('--revision', default='')",
                        "args = p.parse_args()",
                        "d = pathlib.Path(args.local_dir)",
                        "d.mkdir(parents=True, exist_ok=True)",
                        "(d / 'only.gguf').write_bytes(b'gguf')",
                    ]
                ),
                encoding="utf-8",
            )

            mgr = ModelDownloadManager(
                models_dir=str(models_dir),
                work_dir=str(work_dir),
                runner_script=fake_runner,
                python_resolver=_test_python,
            )
            task = mgr.start_download({"repoId": "org/Some-GGUF", "source": "hf-mirror"})

            deadline = time.time() + 10
            latest = task
            while time.time() < deadline:
                latest = mgr.get_task(task["id"]) or latest
                if latest["status"] not in ("queued", "downloading"):
                    break
                time.sleep(0.05)

            self.assertEqual(latest["status"], "failed")
            self.assertIn("config.json", latest["errorMessage"])
            self.assertFalse((models_dir / "Some-GGUF").exists())

    def test_delete_model_respects_active_training_lock(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            models_dir = root / "models"
            work_dir = root / "work"
            target = models_dir / "Qwen3-4B"
            target.mkdir(parents=True)
            (target / "config.json").write_text("{}", encoding="utf-8")

            in_use = True
            mgr = ModelDownloadManager(
                models_dir=str(models_dir),
                work_dir=str(work_dir),
                is_model_in_use=lambda name: in_use and name == "Qwen3-4B",
            )

            with self.assertRaises(RuntimeError):
                mgr.delete_model("Qwen3-4B")
            self.assertTrue(target.exists())

            in_use = False
            mgr.delete_model("Qwen3-4B")
            self.assertFalse(target.exists())

            with self.assertRaises(FileNotFoundError):
                mgr.delete_model("Qwen3-4B")


if __name__ == "__main__":
    unittest.main()
