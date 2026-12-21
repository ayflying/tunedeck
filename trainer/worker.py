"""TuneDeck 内网训练器 HTTP 服务：仅监听内部 Docker 网络，供 GoFrame 后端调用。"""

from __future__ import annotations

import json
import os
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import parse_qs, unquote, urlparse

from compare_engine import CompareEngine
from export_manager import ExportManager
from gpu_probe import query_gpus
from job_runner import JobManager, resolve_llamafactory_cli
from model_downloader import ModelDownloadManager

INTERNAL_TOKEN = os.environ.get("TUNEDECK_TRAINER_TOKEN", "tunedeck-internal-token")
HOST = os.environ.get("TRAINER_HOST", "0.0.0.0")
PORT = int(os.environ.get("TRAINER_PORT", "8090"))
DATA_DIR = os.environ.get("TUNEDECK_DATA_DIR", "/data")
MODELS_DIR = os.environ.get("TUNEDECK_MODELS_DIR", "/models")
OUTPUT_DIR = os.environ.get("TUNEDECK_OUTPUT_DIR", "/output")
WORK_DIR = os.environ.get("TUNEDECK_WORK_DIR", "/work")

manager = JobManager(data_dir=DATA_DIR, output_dir=OUTPUT_DIR, work_dir=WORK_DIR)
compare_engine = CompareEngine(output_dir=OUTPUT_DIR)
export_manager = ExportManager(output_dir=OUTPUT_DIR)
download_manager = ModelDownloadManager(
    models_dir=MODELS_DIR,
    work_dir=WORK_DIR,
    is_model_in_use=manager.is_model_in_use,
)


class TrainerHandler(BaseHTTPRequestHandler):
    """精简 JSON API 处理器，避免额外 Web 框架与训练环境依赖冲突。"""

    def log_message(self, format: str, *args: Any) -> None:
        return  # 保持日志清爽，训练日志已独立落盘

    def _authorized(self) -> bool:
        token = self.headers.get("X-Internal-Token", "")
        if token != INTERNAL_TOKEN:
            self._send_json(HTTPStatus.UNAUTHORIZED, {"error": "内网鉴权密钥无效"})
            return False
        return True

    def _read_json(self) -> dict[str, Any]:
        length = int(self.headers.get("Content-Length", "0") or "0")
        raw = self.rfile.read(length) if length > 0 else b"{}"
        return json.loads(raw.decode("utf-8"))

    def _send_json(self, status: HTTPStatus, data: dict[str, Any]) -> None:
        body = json.dumps(data, ensure_ascii=False).encode("utf-8")
        self.send_response(int(status))
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _stream_compare(self) -> None:
        def emit(event: dict[str, Any]) -> None:
            self.wfile.write((json.dumps(event, ensure_ascii=False) + "\n").encode("utf-8"))
            self.wfile.flush()

        # 不预知响应长度，以关闭连接标识 EOF。同步写入断开时直接退出推理。
        self.close_connection = True
        try:
            self.send_response(HTTPStatus.OK)
            self.send_header("Content-Type", "application/x-ndjson; charset=utf-8")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Connection", "close")
            self.end_headers()
            self.connection.settimeout(30)
            try:
                payload = self._read_json()
                result = compare_engine.run_compare(payload, is_training_active=bool(manager.active_job_id), emit=emit)
            except (ConnectionError, TimeoutError):
                raise
            except Exception as exc:
                emit({"type": "error", "message": str(exc)})
                return
            emit({"type": "done", "result": result})
        except (ConnectionError, TimeoutError):
            return

    def do_GET(self) -> None:  # noqa: N802
        if not self._authorized():
            return
        parsed = urlparse(self.path)
        parts = [p for p in parsed.path.split("/") if p]

        if parsed.path == "/health":
            self._send_json(
                HTTPStatus.OK,
                {
                    "activeJobId": manager.active_job_id,
                    "gpus": query_gpus(),
                    "llamaFactoryReady": resolve_llamafactory_cli() is not None,
                },
            )
            return

        if parsed.path == "/compare/status":
            self._send_json(HTTPStatus.OK, compare_engine.status())
            return

        if len(parts) == 3 and parts[0] == "jobs" and parts[2] == "status":
            status = manager.get_status(parts[1])
            if not status:
                self._send_json(HTTPStatus.NOT_FOUND, {"error": "训练器内存中无此任务记录"})
                return
            self._send_json(HTTPStatus.OK, status)
            return

        if len(parts) == 3 and parts[0] == "jobs" and parts[2] == "logs":
            qs = parse_qs(parsed.query)
            offset = int((qs.get("offset") or ["0"])[0])
            self._send_json(HTTPStatus.OK, manager.read_logs(parts[1], offset))
            return

        if len(parts) == 3 and parts[0] == "exports" and parts[2] == "status":
            status = export_manager.get_status(parts[1])
            if not status:
                self._send_json(HTTPStatus.NOT_FOUND, {"error": "训练器内存中无此融合导出任务"})
                return
            self._send_json(HTTPStatus.OK, status)
            return

        if len(parts) == 3 and parts[0] == "exports" and parts[2] == "logs":
            qs = parse_qs(parsed.query)
            offset = int((qs.get("offset") or ["0"])[0])
            self._send_json(HTTPStatus.OK, export_manager.read_logs(parts[1], offset))
            return

        if parsed.path == "/models/downloads":
            self._send_json(HTTPStatus.OK, {"tasks": download_manager.list_tasks()})
            return

        if len(parts) == 3 and parts[0] == "models" and parts[1] == "downloads":
            task = download_manager.get_task(parts[2])
            if not task:
                self._send_json(HTTPStatus.NOT_FOUND, {"error": "未找到该模型下载任务"})
                return
            self._send_json(HTTPStatus.OK, task)
            return

        if len(parts) == 4 and parts[0] == "models" and parts[1] == "downloads" and parts[3] == "logs":
            qs = parse_qs(parsed.query)
            offset = int((qs.get("offset") or ["0"])[0])
            self._send_json(HTTPStatus.OK, download_manager.read_logs(parts[2], offset))
            return

        self._send_json(HTTPStatus.NOT_FOUND, {"error": "未找到接口"})

    def do_POST(self) -> None:  # noqa: N802
        if not self._authorized():
            return
        parsed = urlparse(self.path)
        parts = [p for p in parsed.path.split("/") if p]

        if parsed.path == "/jobs/start":
            try:
                payload = self._read_json()
                # 启动训练前自动释放对比推理缓存，把完整显存让给训练任务。
                compare_engine.unload()
                manager.start_job(payload)
            except Exception as exc:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
                return
            self._send_json(HTTPStatus.OK, {"ok": True})
            return

        if parsed.path == "/compare/stream":
            self._stream_compare()
            return

        if parsed.path == "/compare/run":
            try:
                payload = self._read_json()
                res = compare_engine.run_compare(payload, is_training_active=bool(manager.active_job_id))
            except Exception as exc:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
                return
            self._send_json(HTTPStatus.OK, res)
            return

        if parsed.path == "/compare/unload":
            try:
                unloaded = compare_engine.unload()
            except Exception as exc:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
                return
            self._send_json(HTTPStatus.OK, {"ok": True, "unloaded": unloaded})
            return

        if len(parts) == 3 and parts[0] == "jobs" and parts[2] == "stop":
            manager.stop_job(parts[1])
            self._send_json(HTTPStatus.OK, {"ok": True})
            return

        if parsed.path == "/exports/start":
            try:
                payload = self._read_json()
                export_manager.start_export(payload)
            except Exception as exc:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
                return
            self._send_json(HTTPStatus.OK, {"ok": True})
            return

        if len(parts) == 3 and parts[0] == "exports" and parts[2] == "stop":
            export_manager.stop_export(parts[1])
            self._send_json(HTTPStatus.OK, {"ok": True})
            return

        if parsed.path == "/models/downloads":
            try:
                payload = self._read_json()
                task = download_manager.start_download(payload)
            except Exception as exc:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
                return
            self._send_json(HTTPStatus.OK, {"task": task})
            return

        if len(parts) == 4 and parts[0] == "models" and parts[1] == "downloads" and parts[3] == "cancel":
            if not download_manager.cancel_download(parts[2]):
                self._send_json(HTTPStatus.NOT_FOUND, {"error": "未找到该模型下载任务"})
                return
            self._send_json(HTTPStatus.OK, {"ok": True})
            return

        self._send_json(HTTPStatus.NOT_FOUND, {"error": "未找到接口"})

    def do_DELETE(self) -> None:  # noqa: N802
        if not self._authorized():
            return
        parsed = urlparse(self.path)
        parts = [p for p in parsed.path.split("/") if p]

        if len(parts) == 2 and parts[0] == "models":
            model_name = unquote(parts[1])
            try:
                download_manager.delete_model(model_name)
            except FileNotFoundError as exc:
                self._send_json(HTTPStatus.NOT_FOUND, {"error": str(exc)})
                return
            except Exception as exc:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
                return
            self._send_json(HTTPStatus.OK, {"ok": True})
            return

        self._send_json(HTTPStatus.NOT_FOUND, {"error": "未找到接口"})


def main() -> None:
    server = ThreadingHTTPServer((HOST, PORT), TrainerHandler)
    print(f"[TuneDeck Trainer] listening on {HOST}:{PORT}", flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()
