#!/bin/sh
# 启动内网训练执行器；优先使用镜像内置的隔离虚拟环境 /opt/tunedeck-venv，
# 避免被宿主机 /work/venv 里的旧版或不兼容依赖污染；仅在精简构建未内置时回退 /work/venv。
set -e
if [ -x /opt/tunedeck-venv/bin/python ]; then
  exec /opt/tunedeck-venv/bin/python /app/trainer/worker.py
elif [ -x /work/venv/bin/python ]; then
  exec /work/venv/bin/python /app/trainer/worker.py
else
  exec python3 /app/trainer/worker.py
fi
