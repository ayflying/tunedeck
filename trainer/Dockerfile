FROM pytorch/pytorch:2.5.1-cuda12.4-cudnn9-runtime

# 构建开关：
#   true（CI 发布的默认镜像）：内置独立 LLaMA-Factory 环境，拉取镜像即可直接开训
#   false：仅打包 worker，运行期复用宿主机挂载的 /work/venv
ARG INSTALL_LLAMAFACTORY=true
ARG PIP_INDEX_URL=https://pypi.org/simple

WORKDIR /app/trainer

# 先装依赖再拷贝轻量脚本，后续仅改 worker Python 代码时可完全复用大依赖层
RUN if [ "$INSTALL_LLAMAFACTORY" = "true" ]; then \
      python3 -m venv --system-site-packages /opt/tunedeck-venv && \
      /opt/tunedeck-venv/bin/pip install --no-cache-dir -i "$PIP_INDEX_URL" \
        "transformers>=4.51.0,<5.0.0" "peft>=0.15.0" "trl>=0.11.0,<0.24.0" \
        "datasets>=3.6.0,<4.1.0" "accelerate>=1.5.0" "bitsandbytes>=0.45.0" \
        "scipy" "sentencepiece" "tiktoken" "llamafactory" "modelscope"; \
    fi

COPY worker.py job_runner.py gpu_probe.py compare_engine.py model_downloader.py download_runner.py entrypoint.sh ./
RUN chmod +x /app/trainer/entrypoint.sh

ENV PYTHONUNBUFFERED=1
EXPOSE 8090

ENTRYPOINT ["/app/trainer/entrypoint.sh"]
