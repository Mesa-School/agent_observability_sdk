import pytest

from conftest import spans
from tools import TOOL_SPECS, calculator, current_time, run_tool, search_docs


def test_calculator_does_arithmetic():
    assert calculator("12 * 7 + 2 ** 3") == "92"
    assert calculator("(1 + 2) / 4") == "0.75"


@pytest.mark.parametrize("expr", ["__import__('os').system('dir')", "x + 1", "(1).__class__", "9 ** 9 ** 9"])
def test_calculator_refuses_anything_but_plain_arithmetic(expr):
    with pytest.raises(ValueError):
        calculator(expr)


def test_current_time_names_the_zone():
    assert "Asia/Kolkata" in current_time("Asia/Kolkata")
    with pytest.raises(ValueError):
        current_time("Mars/Olympus_Mons")


def test_search_docs_finds_the_relevant_note():
    assert "background" in search_docs("does tracing slow down my LLM calls?").lower()


def test_every_tool_has_a_spec():
    assert {t["function"]["name"] for t in TOOL_SPECS} == {"calculator", "current_time", "search_docs"}


def test_run_tool_records_a_tool_span_with_input_and_output(store):
    assert run_tool("calculator", '{"expression": "6 * 7"}') == "42"
    [s] = spans(store)
    assert (s["type"], s["name"], s["status"]) == ("tool", "calculator", "ok")
    assert s["input"] == {"expression": "6 * 7"} and s["output"] == "42"


def test_a_failing_tool_is_an_error_span_and_the_model_gets_the_message(store):
    result = run_tool("calculator", '{"expression": "1 / 0"}')
    assert result.startswith("Error:")
    [s] = spans(store)
    assert s["status"] == "error" and "ZeroDivisionError" in s["error"]


def test_unknown_tools_and_bad_arguments_are_reported_not_raised(store):
    assert run_tool("teleport", "{}").startswith("Error:")
    assert run_tool("calculator", "not json").startswith("Error:")
    assert [s["status"] for s in spans(store)] == ["error", "error"]
