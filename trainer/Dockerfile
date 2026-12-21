FROM pytorch/pytorch:2.5.1-cuda12.4-cudnn9-runtime

# 构建开关：
#   true（CI 发布的默认镜像）：内置独立 LLaMA-Factory 环境，拉取镜像即可直接开训
#   false：仅打包 worker，运行期复用宿主机挂载的 /work/venv
ARG INSTALL_LLAMAFACTORY=true
ARG PIP_INDEX_URL=https://pypi.org/simple
ARG LLAMA_CPP_TAG=b13331

WORKDIR /app/trainer

# 1. 先装核心训练依赖（LLaMA-Factory >= 0.9.5 + Transformers >= 5.0 向下兼容旧模型并原生支持 Qwen3.5），
#    保持该大层稳定以便跨构建命中 registry 缓存
RUN if [ "$INSTALL_LLAMAFACTORY" = "true" ]; then \
      python3 -m venv --system-site-packages /opt/tunedeck-venv && \
      /opt/tunedeck-venv/bin/pip install --no-cache-dir -i "$PIP_INDEX_URL" \
        "llamafactory>=0.9.5" "transformers>=5.0.0" "bitsandbytes>=0.45.0" \
        "scipy" "sentencepiece" "tiktoken" "pillow" "modelscope" && \
      /opt/tunedeck-venv/bin/python -c "import llamafactory, transformers, peft, bitsandbytes; print('TuneDeck Trainer deps OK -> llamafactory:', llamafactory.__version__, 'transformers:', transformers.__version__, 'peft:', peft.__version__)"; \
    fi

# 2. 轻量集成 llama.cpp 官方预编译量化工具（llama-quantize）与 convert_hf_to_gguf.py，
#    使用内置 python3 urllib 下载（pytorch runtime 基础镜像未预装 curl），
#    用于融合后的模型一键导出为 Ollama 可用的 GGUF（F16 / Q8_0 / Q5_K_M / Q4_K_M）
RUN set -eux; \
    mkdir -p /opt/llama-cpp /tmp/llama-src /tmp/llama-bin; \
    python3 -c "import urllib.request; \
      urllib.request.urlretrieve('https://github.com/ggml-org/llama.cpp/releases/download/${LLAMA_CPP_TAG}/llama-${LLAMA_CPP_TAG}-bin-ubuntu-x64.tar.gz', '/tmp/llama-bin.tar.gz'); \
      urllib.request.urlretrieve('https://github.com/ggml-org/llama.cpp/archive/refs/tags/${LLAMA_CPP_TAG}.tar.gz', '/tmp/llama-src.tar.gz')"; \
    tar -xzf /tmp/llama-bin.tar.gz -C /tmp/llama-bin; \
    find /tmp/llama-bin \( -type f -o -type l \) \( -name "llama-quantize" -o -name "*.so*" \) -exec cp -a {} /opt/llama-cpp/ \;; \
    chmod +x /opt/llama-cpp/llama-quantize; \
    tar -xzf /tmp/llama-src.tar.gz -C /tmp/llama-src --strip-components=1 \
      "llama.cpp-${LLAMA_CPP_TAG}/convert_hf_to_gguf.py" \
      "llama.cpp-${LLAMA_CPP_TAG}/conversion" \
      "llama.cpp-${LLAMA_CPP_TAG}/gguf-py"; \
    cp /tmp/llama-src/convert_hf_to_gguf.py /opt/llama-cpp/convert_hf_to_gguf.py; \
    cp -r /tmp/llama-src/conversion /opt/llama-cpp/conversion; \
    cp -r /tmp/llama-src/gguf-py/gguf /opt/llama-cpp/gguf; \
    if [ -f /opt/conda/lib/libgomp.so.1 ]; then ln -sf /opt/conda/lib/libgomp.so.1 /opt/llama-cpp/libgomp.so.1; fi; \
    ! (LD_LIBRARY_PATH=/opt/llama-cpp:/opt/conda/lib ldd /opt/llama-cpp/llama-quantize | grep "not found"); \
    if [ -x /opt/tunedeck-venv/bin/python ]; then \
      /opt/tunedeck-venv/bin/python /opt/llama-cpp/convert_hf_to_gguf.py --help >/dev/null; \
    fi; \
    rm -rf /tmp/llama-bin /tmp/llama-bin.tar.gz /tmp/llama-src /tmp/llama-src.tar.gz

# 3. 最后拷贝轻量 Python 业务逻辑，后续迭代仅重建几十 KB 的顶层
COPY worker.py job_runner.py gpu_probe.py compare_engine.py compare_stream.py export_manager.py export_runner.py model_downloader.py download_runner.py entrypoint.sh ./
RUN chmod +x /app/trainer/entrypoint.sh

ENV PYTHONUNBUFFERED=1
EXPOSE 8090

ENTRYPOINT ["/app/trainer/entrypoint.sh"]
