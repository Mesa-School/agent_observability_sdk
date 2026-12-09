import pytest

import llmtrace


@pytest.fixture(autouse=True)
def _reset_tracing():
    """Every test starts and ends with tracing switched off."""
    llmtrace.shutdown()
    yield
    llmtrace.shutdown()
