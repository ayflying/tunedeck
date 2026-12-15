#!/bin/sh
# 启动内网训练执行器；不对外暴露 7860，仅由 GoFrame 后端在 Docker 内网调度。
set -e
exec python3 /app/trainer/worker.py
