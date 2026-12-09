"""Anthropic client wrapper: messages.create, sync and async, streaming included."""
from __future__ import annotations

import json

from ._common import Accumulator, patch_method, simple_params, tool_names

_PARAMS = ("max_tokens", "temperature", "top_p", "top_k", "thinking", "tool_choice", "stream")


def _dump(obj) -> dict:
    if obj is None:
        return {}
    if isinstance(obj, dict):
        return dict(obj)
    return obj.model_dump(exclude_none=True)


def _on_request(sp, kwargs):
    sp.provider = "anthropic"
    sp.model = kwargs.get("model")
    sp.set_attribute("request_model", sp.model)
    params = simple_params(kwargs, _PARAMS)
    if params:
        sp.set_attribute("params", params)
    if kwargs.get("tools"):
        sp.set_attribute("tools", tool_names(kwargs["tools"]))
    if sp._state.capture_content:
        sp.input = {"messages": kwargs.get("messages")}
        if kwargs.get("system") is not None:
            sp.input = {"system": kwargs["system"], **sp.input}


def _usage_attributes(sp, usage: dict) -> None:
    if usage.get("service_tier"):
        sp.set_attribute("service_tier", usage["service_tier"])
    if usage.get("inference_geo"):
        sp.set_attribute("inference_geo", usage["inference_geo"])


def _on_response(sp, msg):
    sp.model = getattr(msg, "model", None) or sp.model
    usage = _dump(getattr(msg, "usage", None))
    if usage:
        sp.usage_raw, sp.usage_kind = usage, "anthropic.messages"
        _usage_attributes(sp, usage)
    if getattr(msg, "stop_reason", None):
        sp.set_attribute("finish_reason", msg.stop_reason)
    if sp._state.capture_content:
        sp.output = getattr(msg, "content", None)


class MessagesAccumulator(Accumulator):
    def __init__(self, span):
        super().__init__(span)
        self.model = self.stop = None
        self.usage: dict = {}
        self.blocks: dict = {}

    def add(self, ev):
        etype = getattr(ev, "type", "")
        if etype == "message_start":
            self.model = ev.message.model
            self.usage = _dump(ev.message.usage)
        elif etype == "content_block_start" and self.capture:
            block = ev.content_block
            if block.type == "text":
                self.blocks[ev.index] = {"type": "text", "text": ""}
            elif block.type == "tool_use":
                self.blocks[ev.index] = {"type": "tool_use", "id": block.id, "name": block.name, "_json": ""}
            elif block.type == "thinking":
                self.blocks[ev.index] = {"type": "thinking", "thinking": ""}
        elif etype == "content_block_delta":
            self.span.mark_first_token()
            if not self.capture or ev.index not in self.blocks:
                return
            d, block = ev.delta, self.blocks[ev.index]
            if d.type == "text_delta":
                block["text"] += d.text
            elif d.type == "input_json_delta":
                block["_json"] += d.partial_json
            elif d.type == "thinking_delta":
                block["thinking"] += d.thinking
        elif etype == "message_delta":
            if ev.delta.stop_reason:
                self.stop = ev.delta.stop_reason
            # message_delta usage is cumulative: later values replace earlier ones
            self.usage.update({k: v for k, v in _dump(ev.usage).items() if v is not None})

    def apply(self):
        sp = self.span
        sp.model = self.model or sp.model
        if self.usage:
            sp.usage_raw, sp.usage_kind = self.usage, "anthropic.messages"
            _usage_attributes(sp, self.usage)
        if self.stop:
            sp.set_attribute("finish_reason", self.stop)
        if self.capture:
            out = []
            for i in sorted(self.blocks):
                block = dict(self.blocks[i])
                raw = block.pop("_json", None)
                if raw is not None:
                    try:
                        block["input"] = json.loads(raw) if raw else {}
                    except ValueError:
                        block["input"] = raw
                out.append(block)
            sp.output = out


def wrap_anthropic(client):
    patch_method(client.messages, "create",
                 span_name=lambda kw: f"chat {kw.get('model', '')}".strip(),
                 on_request=_on_request, on_response=_on_response,
                 accumulator=MessagesAccumulator)
    return client
