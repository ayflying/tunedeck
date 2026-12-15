#!/bin/bash
# 建 venv 到 /work/venv（持久化卷，重建容器不丢）
set -e
python3 -m venv /work/venv
/work/venv/bin/pip install -q --upgrade pip -i https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple
/work/venv/bin/pip install --no-cache-dir -q --timeout 180 --retries 5 \
  torch==2.5.1 torchvision==0.20.1 --index-url https://download.pytorch.org/whl/cu124
/work/venv/bin/pip install --no-cache-dir -q --timeout 180 --retries 5 \
  "transformers>=4.45,<4.52" "peft>=0.13" "trl==0.12.2" "datasets" "accelerate>=1.0,<1.6" "bitsandbytes==0.45.0" \
  -i https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple
echo "setup done"
