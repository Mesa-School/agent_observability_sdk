"""OpenAI client wrapper: chat.completions.create and responses.create, sync and async, streaming included."""
from __future__ import annotations

from ._common import Accumulator, patch_method, simple_params, tool_names

_PARAMS = ("temperature", "top_p", "max_tokens", "max_completion_tokens", "max_output_tokens", "n",
           "seed", "presence_penalty", "frequency_penalty", "reasoning_effort", "reasoning",
           "parallel_tool_calls", "tool_choice", "stream")


def provider_name(client) -> str:
    """The same client class talks to OpenAI, OpenRouter, Azure or any OpenAI-compatible server."""
    host = (getattr(getattr(client, "base_url", None), "host", "") or "").lower()
    if not host or host == "api.openai.com":
        return "openai"
    if host == "openrouter.ai" or host.endswith(".openrouter.ai"):
        return "openrouter"
    if host.endswith(".openai.azure.com"):
        return "azure_openai"
    return host


def _request(kind: str, provider: str = "openai"):
    def on_request(sp, kwargs):
        sp.provider = provider
        sp.model = kwargs.get("model")
        sp.set_attribute("request_model", sp.model)
        params = simple_params(kwargs, _PARAMS)
        if params:
            sp.set_attribute("params", params)
        if kwargs.get("service_tier"):
            sp.set_attribute("service_tier", kwargs["service_tier"])
        if kwargs.get("tools"):
            sp.set_attribute("tools", tool_names(kwargs["tools"]))
        if sp._state.capture_content:
            if kind == "openai.chat":
                sp.input = kwargs.get("messages")
            else:
                sp.input = {k: kwargs[k] for k in ("instructions", "input") if k in kwargs}
    return on_request


def _common_response(sp, resp, kind):
    sp.model = getattr(resp, "model", None) or sp.model
    usage = getattr(resp, "usage", None)
    if usage is not None:
        sp.usage_raw, sp.usage_kind = usage, kind
    tier = getattr(resp, "service_tier", None)
    if tier:
        sp.set_attribute("service_tier", tier)
    upstream = getattr(resp, "provider", None)  # OpenRouter: which provider served the call
    if isinstance(upstream, str) and upstream:
        sp.set_attribute("upstream_provider", upstream)


def _chat_response(sp, resp):
    _common_response(sp, resp, "openai.chat")
    choices = getattr(resp, "choices", None) or []
    if choices:
        if choices[0].finish_reason:
            sp.set_attribute("finish_reason", choices[0].finish_reason)
        if sp._state.capture_content:
            sp.output = choices[0].message if len(choices) == 1 else [c.message for c in choices]


def _responses_response(sp, resp):
    _common_response(sp, resp, "openai.responses")
    status = getattr(resp, "status", None)
    if status:
        sp.set_attribute("finish_reason", status)
    if sp._state.capture_content:
        sp.output = getattr(resp, "output", None)


class ChatAccumulator(Accumulator):
    def __init__(self, span):
        super().__init__(span)
        self.text: list = []
        self.tool_calls: dict = {}
        self.finish = self.usage = self.model = self.tier = None

    def add(self, chunk):
        self.model = getattr(chunk, "model", None) or self.model
        self.tier = getattr(chunk, "service_tier", None) or self.tier
        if getattr(chunk, "usage", None) is not None:
            self.usage = chunk.usage
        for choice in getattr(chunk, "choices", None) or []:
            if choice.finish_reason:
                self.finish = choice.finish_reason
            delta = choice.delta
            if delta is None or choice.index != 0:
                continue
            if delta.content:
                self.span.mark_first_token()
                if self.capture:
                    self.text.append(delta.content)
            for tc in delta.tool_calls or []:
                self.span.mark_first_token()
                if self.capture:
                    call = self.tool_calls.setdefault(tc.index, {"id": None, "name": None, "arguments": ""})
                    call["id"] = tc.id or call["id"]
                    if tc.function is not None:
                        call["name"] = tc.function.name or call["name"]
                        call["arguments"] += tc.function.arguments or ""

    def apply(self):
        sp = self.span
        sp.model = self.model or sp.model
        if self.usage is not None:
            sp.usage_raw, sp.usage_kind = self.usage, "openai.chat"
        if self.finish:
            sp.set_attribute("finish_reason", self.finish)
        if self.tier:
            sp.set_attribute("service_tier", self.tier)
        if self.capture:
            out = {"role": "assistant", "content": "".join(self.text)}
            if self.tool_calls:
                out["tool_calls"] = [self.tool_calls[i] for i in sorted(self.tool_calls)]
            sp.output = out


class ResponsesAccumulator(Accumulator):
    def __init__(self, span):
        super().__init__(span)
        self.text: list = []
        self.final = None

    def add(self, event):
        etype = getattr(event, "type", "")
        if etype == "response.output_text.delta":
            self.span.mark_first_token()
            if self.capture:
                self.text.append(event.delta)
        elif etype in ("response.completed", "response.incomplete", "response.failed"):
            self.final = event.response

    def apply(self):
        if self.final is not None:
            _responses_response(self.span, self.final)
        if self.capture:
            self.span.output = {"text": "".join(self.text)}


def wrap_openai(client):
    provider = provider_name(client)
    patch_method(client.chat.completions, "create",
                 span_name=lambda kw: f"chat {kw.get('model', '')}".strip(),
                 on_request=_request("openai.chat", provider), on_response=_chat_response,
                 accumulator=ChatAccumulator)
    responses = getattr(client, "responses", None)
    if responses is not None:
        patch_method(responses, "create",
                     span_name=lambda kw: f"responses {kw.get('model', '')}".strip(),
                     on_request=_request("openai.responses", provider), on_response=_responses_response,
                     accumulator=ResponsesAccumulator)
    return client
