"""trainer 模块核心逻辑单元测试（不依赖 GPU 即可运行）。"""

from pathlib import Path
import tempfile
import unittest

from compare_engine import _safe_resolve_dir, format_compare_prompt
from job_runner import (
    JobState,
    build_dataset_info,
    build_multi_dataset_info,
    find_latest_checkpoint,
    normalize_dataset_specs,
    parse_progress_line,
    render_train_yaml,
)


class TestTrainerJobRunner(unittest.TestCase):
    def test_build_dataset_info_messages(self) -> None:
        info = build_dataset_info("ds_1", "train.jsonl", "messages")
        self.assertEqual(info["ds_1"]["formatting"], "sharegpt")
        self.assertEqual(info["ds_1"]["columns"]["messages"], "messages")

    def test_build_dataset_info_text_pt(self) -> None:
        info = build_dataset_info("ds_pt", "code.jsonl", "text")
        self.assertEqual(info["ds_pt"]["file_name"], "code.jsonl")
        self.assertEqual(info["ds_pt"]["columns"]["prompt"], "text")

    def test_multi_dataset_specs_and_info(self) -> None:
        specs = normalize_dataset_specs(
            {
                "datasets": [
                    {"relPath": "users/1/a.jsonl", "format": "messages"},
                    {"relPath": "users/1/b.jsonl", "format": "alpaca"},
                ]
            }
        )
        self.assertEqual(len(specs), 2)
        ds_key, ds_info = build_multi_dataset_info(
            "12345678-abcd",
            [("00_a.jsonl", "messages"), ("01_b.jsonl", "alpaca")],
        )
        self.assertEqual(ds_key, "user_ds_12345678_0,user_ds_12345678_1")
        self.assertIn("user_ds_12345678_0", ds_info)
        self.assertIn("user_ds_12345678_1", ds_info)
        self.assertEqual(ds_info["user_ds_12345678_1"]["formatting"], "alpaca")

        # 兼容单数据集旧入参
        single = normalize_dataset_specs({"datasetRelPath": "users/1/only.jsonl", "datasetFormat": "text"})
        self.assertEqual(single, [{"relPath": "users/1/only.jsonl", "format": "text"}])

    def test_render_train_yaml(self) -> None:
        payload = {
            "modelPath": "/models/qwen3-8b",
            "stage": "sft",
            "finetuningType": "lora",
            "template": "qwen3",
            "hyperparams": {
                "loraRank": 32,
                "loraAlpha": 64,
                "numTrainEpochs": 3,
                "learningRate": 0.0001,
                "quantizationBit": 4,
                "bf16": True,
            },
        }
        yaml_text = render_train_yaml(payload, Path("/work/jobs/1/dataset"), "ds_1", Path("/output/u1/j1"))
        self.assertIn("lora_rank: 32", yaml_text)
        self.assertIn("quantization_bit: 4", yaml_text)
        self.assertIn("trust_remote_code: true", yaml_text)
        self.assertIn('model_name_or_path: "/models/qwen3-8b"', yaml_text)
        self.assertIn('template: "qwen3"', yaml_text)

    def test_render_train_yaml_pt_and_resume_adapter(self) -> None:
        payload = {
            "modelPath": "/models/qwen3-8b",
            "stage": "pt",
            "finetuningType": "lora",
            "template": "qwen3",
            "hyperparams": {"quantizationBit": 4, "bf16": True},
        }
        yaml_text = render_train_yaml(
            payload,
            Path("/work/jobs/2/dataset"),
            "ds_pt",
            Path("/output/u1/j2"),
            adapter_path=Path("/output/u1/j1"),
        )
        self.assertIn('stage: "pt"', yaml_text)
        # PT 必须显式指定 empty 模板，避免 LLaMA-Factory 自动 parse_template 触发 Qwen3.5 Jinja 报错
        self.assertIn('template: "empty"', yaml_text)
        self.assertIn('adapter_name_or_path:', yaml_text)

    def test_find_latest_checkpoint_and_resume_yaml(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            out_dir = Path(tmp)
            ckpt25 = out_dir / "checkpoint-25"
            ckpt50 = out_dir / "checkpoint-50"
            ckpt75_broken = out_dir / "checkpoint-75"
            ckpt25.mkdir()
            ckpt50.mkdir()
            ckpt75_broken.mkdir()
            (ckpt25 / "trainer_state.json").write_text("{}", encoding="utf-8")
            (ckpt50 / "adapter_config.json").write_text("{}", encoding="utf-8")

            latest = find_latest_checkpoint(out_dir)
            self.assertEqual(latest, ckpt50)

            yaml_text = render_train_yaml(
                {"modelPath": "/models/qwen3-8b", "stage": "sft", "template": "qwen3"},
                Path("/work/jobs/3/dataset"),
                "ds_3",
                out_dir,
                resume_checkpoint=latest,
            )
            self.assertIn("save_steps: 25", yaml_text)
            self.assertIn("save_total_limit: 2", yaml_text)
            self.assertIn("overwrite_output_dir: false", yaml_text)
            self.assertIn("resume_from_checkpoint:", yaml_text)

    def test_parse_progress_line(self) -> None:
        st = JobState(job_id="j1", status="running")
        # 权重加载与分词进度条不得污染训练步数与进度
        parse_progress_line("Loading weights: 100%|████| 760/760 [00:09<00:00, 82.87it/s]", st)
        parse_progress_line("Running tokenizer on dataset: 100%|████| 1814/1814 [00:01<00:00, 1200it/s]", st)
        self.assertEqual(st.current_step, 0)
        self.assertEqual(st.total_steps, 0)
        self.assertAlmostEqual(st.progress, 0.0)

        parse_progress_line(" 15/30 [00:45<00:45] {'loss': 1.2345, 'epoch': 1.5}", st)
        self.assertEqual(st.current_step, 15)
        self.assertEqual(st.total_steps, 30)
        self.assertAlmostEqual(st.progress, 50.0)
        self.assertAlmostEqual(st.current_loss, 1.2345)

        # 兼容 Transformers 5.x 引号包裹的 loss 字符串与 Total optimization steps
        st2 = JobState(job_id="j2", status="running")
        parse_progress_line("  Total optimization steps = 297", st2)
        self.assertEqual(st2.total_steps, 297)
        parse_progress_line("  0%| | 0/297 [00:00<?, ?it/s]\r  0%| | 1/297 [00:28<2:20:09, 28.41s/it]", st2)
        parse_progress_line("{'loss': '1.007', 'grad_norm': '0.6737', 'learning_rate': '0', 'epoch': '0.01018'}", st2)
        self.assertEqual(st2.current_step, 1)
        self.assertEqual(st2.total_steps, 297)
        self.assertAlmostEqual(st2.current_loss, 1.007)

    def test_compare_prompt_and_path_guard(self) -> None:
        class DummyTok:
            def apply_chat_template(self, messages, tokenize=False, add_generation_prompt=True, enable_thinking=False):
                return f"thinking={enable_thinking}|count={len(messages)}"

        out = format_compare_prompt(DummyTok(), "你好", "系统提示", False)
        self.assertEqual(out, "thinking=False|count=2")

        root = Path.cwd().resolve()
        with self.assertRaises(ValueError):
            _safe_resolve_dir(root, "../../etc")

    def test_compare_multiturn_history_and_budget_trim(self) -> None:
        from compare_engine import fit_compare_prompt_to_budget, normalize_compare_history

        class BudgetTokenizer:
            def apply_chat_template(self, messages, tokenize=False, add_generation_prompt=True, enable_thinking=False):
                return "\n".join(f"{m['role']}:{m['content']}" for m in messages)

            def encode(self, text, add_special_tokens=False):
                return list(text)

        raw = [
            {"role": "system", "content": "ignored"},
            {"role": "user", "content": "第一段设定主角叫林渊"},
            {"role": "assistant", "content": "林渊推开了古庙大门" * 5},
            {"role": "user", "content": "继续写"},
            {"role": "assistant", "content": "一阵寒风吹过"},
        ]
        cleaned = normalize_compare_history(raw)
        self.assertEqual(len(cleaned), 4)
        self.assertEqual(cleaned[0]["role"], "user")

        text, kept = fit_compare_prompt_to_budget(
            tokenizer=BudgetTokenizer(),
            prompt="接下来发生了什么",
            system_prompt="你是小说助手",
            history=cleaned,
            enable_thinking=False,
            max_context_tokens=60,
        )
        # 预算紧张时应裁剪掉最早一轮，同时保留 system 和最新一轮历史与当前问题
        self.assertEqual(kept, 2)
        self.assertIn("system:你是小说助手", text)
        self.assertIn("assistant:一阵寒风吹过", text)
        self.assertIn("user:接下来发生了什么", text)


if __name__ == "__main__":
    unittest.main()
