#!/bin/sh
# 启动内网训练执行器；优先使用包含 torch/transformers/peft 的虚拟环境 Python，
# 确保微调效果对比推理可直接加载 4-bit 底座与 LoRA，且不对外暴露任何 WebUI 端口。
set -e
if [ -x /work/venv/bin/python ]; then
  exec /work/venv/bin/python /app/trainer/worker.py
elif [ -x /opt/tunedeck-venv/bin/python ]; then
  exec /opt/tunedeck-venv/bin/python /app/trainer/worker.py
else
  exec python3 /app/trainer/worker.py
fi
