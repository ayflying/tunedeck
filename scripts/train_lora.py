import json
import torch
from datasets import load_dataset
from peft import LoraConfig, get_peft_model, prepare_model_for_kbit_training
from transformers import (
    AutoTokenizer, AutoModelForCausalLM, BitsAndBytesConfig,
    TrainingArguments,
)
from trl import SFTTrainer, SFTConfig

MODEL = "/models/qwen3-8b"
DATA = "/data/train.jsonl"
OUT = "/output/adapter"
print("torch:", torch.__version__, "cuda:", torch.cuda.is_available(), flush=True)

tok = AutoTokenizer.from_pretrained(MODEL)
if tok.pad_token is None:
    tok.pad_token = tok.eos_token

ds = load_dataset("json", data_files=DATA, split="train")
print("dataset rows:", len(ds), flush=True)

dataset = ds
epochs = 3


def formatting_func(example):
    return tok.apply_chat_template(
        example["messages"], tokenize=False, add_generation_prompt=False
    )


bnb = BitsAndBytesConfig(
    load_in_4bit=True,
    bnb_4bit_compute_dtype=torch.bfloat16,
    bnb_4bit_quant_type="nf4",
    bnb_4bit_use_double_quant=True,
)
model = AutoModelForCausalLM.from_pretrained(
    MODEL, quantization_config=bnb, device_map="auto", torch_dtype=torch.bfloat16
)
model = prepare_model_for_kbit_training(model)
lora = LoraConfig(
    r=32, lora_alpha=64,
    target_modules=["q_proj", "k_proj", "v_proj", "o_proj", "gate_proj", "up_proj", "down_proj"],
    lora_dropout=0.05, bias="none", task_type="CAUSAL_LM",
)
model = get_peft_model(model, lora)
model.print_trainable_parameters()

args = SFTConfig(
    output_dir=OUT,
    per_device_train_batch_size=1,
    gradient_accumulation_steps=8,
    num_train_epochs=3,
    learning_rate=1e-4,
    lr_scheduler_type="cosine",
    warmup_ratio=0.05,
    logging_steps=1,
    save_strategy="epoch",
    bf16=True,
    bf16_full_eval=False,
    max_grad_norm=1.0,
    optim="adamw_8bit",
    report_to="none",
    dataloader_num_workers=0,
    seed=42,
    max_length=1024,
    dataset_text_field=None,
    packing=False,
)

trainer = SFTTrainer(
    model=model,
    args=args,
    train_dataset=dataset,
    tokenizer=tok,
    formatting_func=formatting_func,
)
trainer.train()
trainer.save_model(OUT)
tok.save_pretrained(OUT)
print("DONE", flush=True)
