import json
import threading
import unittest
from http.client import HTTPConnection
from http.server import ThreadingHTTPServer
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

import worker
from compare_engine import CompareEngine
from compare_stream import CompareStreamer


class ByteTokenizer:
    all_special_tokens = ["<think>", "</think>", "<eos>"]

    def decode(self, ids, **kwargs):
        return bytes(ids).decode(errors="replace")


class Tokens(bytes):
    def reshape(self, *_):
        return self

    def tolist(self):
        return list(self)


class StreamTests(unittest.TestCase):
    def test_prefill_and_split_markers(self):
        for prompt, prefix in [("assistant\n<think>\n", ""), ("assistant", "<think>")]:
            events = []
            stream = CompareStreamer(ByteTokenizer(), prompt, "tuned", events.append)
            stream.put(Tokens(b"ignore prompt"))
            for b in (prefix + " 思考🙂\n</think>\n你 好\n第二行<eos>").encode():
                stream.put(Tokens([b]))
            self.assertGreater(len(events), 2)
            stream.end()
            self.assertEqual(stream.fields, {"thinking": "思考🙂", "reply": "你 好\n第二行"})
            for field, text in stream.fields.items():
                self.assertEqual(text, "".join(e["text"] for e in events if e["field"] == field))

    def test_no_thinking(self):
        events = []
        stream = CompareStreamer(ByteTokenizer(), "assistant\n<think>\n</think>\n", "base", events.append)
        stream.put(None)
        stream.put(Tokens(b"3 < 4<|im_end|>"))
        stream.end()
        self.assertEqual(events, [{"type": "delta", "side": "base", "field": "reply", "text": "3 < 4"}])

    def test_disconnect_releases_engine(self):
        def disconnected(event):
            raise BrokenPipeError

        def generate(**kwargs):
            stream = CompareStreamer(ByteTokenizer(), "", "base", kwargs["emit"])
            stream.put(None)
            stream.put(Tokens(b"abc"))

        with TemporaryDirectory() as root:
            Path(root, "adapter_config.json").touch()
            engine = CompareEngine(root)
            with patch.object(engine, "_ensure_loaded"), patch.object(engine, "_generate", side_effect=generate) as gen:
                with self.assertRaises(BrokenPipeError):
                    engine.run_compare({"modelPath": root, "prompt": "test"}, False, disconnected)
                self.assertFalse(engine.status()["busy"])
                self.assertEqual(gen.call_count, 1)

    def test_http_stream_before_completion_and_error(self):
        proceed = threading.Event()

        def compare(payload, is_training_active, emit):
            if not payload:
                raise ValueError("缺少参数")
            emit({"type": "delta", "side": "base", "field": "reply", "text": "你好"})
            if not proceed.wait(3):
                raise TimeoutError
            return {"base": {"reply": "你好", "thinking": ""}}

        with patch.object(worker.compare_engine, "run_compare", side_effect=compare), ThreadingHTTPServer(
            ("127.0.0.1", 0), worker.TrainerHandler
        ) as server:
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                for body in [b'{"prompt":"test"}', b'{}']:
                    client = HTTPConnection(*server.server_address, timeout=3)
                    client.request("POST", "/compare/stream", body, {"X-Internal-Token": worker.INTERNAL_TOKEN})
                    with client.getresponse() as response:
                        self.assertEqual(response.headers.get_content_type(), "application/x-ndjson")
                        first = json.loads(response.readline())
                        if body == b'{}':
                            self.assertEqual(first, {"type": "error", "message": "缺少参数"})
                        else:
                            self.assertEqual(first["text"], "你好")
                            proceed.set()
                            self.assertEqual(json.loads(response.readline())["type"], "done")
                        self.assertEqual(response.read(), b"")
                    client.close()
            finally:
                proceed.set()
                server.shutdown()
                thread.join()
