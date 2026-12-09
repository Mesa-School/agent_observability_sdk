"""How much time does tracing add to each call, when the database is slow?

The store below sleeps 50 ms per batch, standing in for a slow or distant database.
The request path only appends to a queue, so its cost stays in microseconds.

    python benchmarks/overhead_benchmark.py
"""
import statistics
import time

import llmtrace

N = 20_000


class SlowStore:
    def __init__(self):
        self.written = 0

    def write_spans(self, spans):
        time.sleep(0.05)
        self.written += len(spans)


def one_call(traced: bool) -> None:
    if traced:
        with llmtrace.span("chat gpt-6.2-sol", type="llm") as s:
            s.set_model("gpt-6.2-sol", provider="openai")
            s.set_usage({"input_tokens": 1200, "output_tokens": 300})
    # an untraced call does no tracing work at all


def per_call_us(traced: bool) -> list:
    samples = []
    for _ in range(N):
        t = time.perf_counter_ns()
        one_call(traced)
        samples.append((time.perf_counter_ns() - t) / 1000)
    return samples


def main() -> None:
    store = SlowStore()
    llmtrace.init(store=store, project="bench", max_queue=N * 2)
    traced = per_call_us(True)
    baseline = per_call_us(False)
    q = statistics.quantiles(traced, n=100)
    print(f"{N} spans; the store takes 50 ms per batch")
    print(f"request-path cost per span: median {statistics.median(traced):.1f} us, "
          f"p99 {q[98]:.1f} us (empty call: {statistics.median(baseline):.2f} us)")
    started = time.perf_counter()
    llmtrace.flush(timeout_s=60)
    print(f"background export finished {time.perf_counter() - started:.2f}s later; "
          f"{store.written} spans written; stats {llmtrace.stats()}")
    llmtrace.shutdown()


if __name__ == "__main__":
    main()
