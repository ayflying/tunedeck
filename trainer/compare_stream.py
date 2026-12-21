"""在 generate 的调用线程内分流思考和正文，不额外启动生成线程。"""

from __future__ import annotations

import re
from typing import Any, Callable

Emit = Callable[[dict[str, Any]], None]


class CompareStreamer:
    """实现 Transformers 的 put/end 协议。写入异常直接中断 generate，释放推理锁。"""

    def __init__(self, tokenizer: Any, prompt: str, side: str, emit: Emit) -> None:
        self.tokenizer = tokenizer
        self.side = side
        self.emit = emit
        self.fields = {"thinking": "", "reply": ""}
        self.field = "thinking" if prompt.rstrip().endswith("<think>") else "reply"
        self._prompt = True
        self._ids: list[int] = []
        self._printed = 0
        self._pending = ""
        self._space = {"thinking": "", "reply": ""}
        # 有些分词器把思考标签注册为特殊 token，不能直接 skip_special_tokens。
        markers = {"<think>", "</think>", "<|im_end|>", "<|endoftext|>"}
        markers.update(str(t) for t in getattr(tokenizer, "all_special_tokens", []) if t)
        self._marker = re.compile("|".join(re.escape(t) for t in sorted(markers, key=len, reverse=True)))
        self._prefixes = {t[:i] for t in markers for i in range(1, len(t))}
        self._max_prefix = max(map(len, self._prefixes))

    def put(self, value: Any) -> None:
        if self._prompt:  # generate 首次回调的是输入序列，不属于模型输出。
            self._prompt = False
            return
        self._ids.extend(value.reshape(-1).tolist())
        # 完整前缀解码以保留词间空格。暂存末尾不完整的 UTF-8 字节，避免中文乱码。
        decoded = self.tokenizer.decode(self._ids, skip_special_tokens=False, clean_up_tokenization_spaces=False)
        stable = decoded.rstrip("�")
        self._pending += stable[self._printed:]
        self._printed = len(stable)
        self._drain()

    def end(self) -> None:
        self._drain(final=True)

    def _drain(self, final: bool = False) -> None:
        start = 0
        for match in self._marker.finditer(self._pending):
            self._append(self._pending[start:match.start()])
            if match[0] == "<think>":
                self.field = "thinking"
            elif match[0] == "</think>":
                self.field = "reply"
            start = match.end()
        tail = self._pending[start:]
        # 只缓存可能跨 token 的标记前缀，普通文字立即下发。
        if not final:
            for size in range(min(len(tail), self._max_prefix), 0, -1):
                if tail[-size:] in self._prefixes:
                    self._pending = tail[-size:]
                    self._append(tail[:-size])
                    return
        self._pending = ""
        self._append(tail)

    def _append(self, text: str) -> None:
        # 延迟尾部空白，保证增量拼接与最终结果的 strip 语义一致。
        field = self.field
        text = self._space[field] + text if self.fields[field] else text.lstrip()
        delta = text.rstrip()
        self._space[field] = text[len(delta):]
        if delta:
            self.fields[field] += delta
            self.emit({"type": "delta", "side": self.side, "field": field, "text": delta})
