"""Provider wrappers. wrap() patches one client instance in place and returns it."""


def wrap(client):
    module = type(client).__module__
    if module.startswith("openai"):
        from .openai import wrap_openai
        return wrap_openai(client)
    if module.startswith("anthropic"):
        from .anthropic import wrap_anthropic
        return wrap_anthropic(client)
    raise TypeError(f"llmtrace.wrap() supports OpenAI and Anthropic clients, not {type(client).__name__}")
