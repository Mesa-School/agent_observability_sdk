import threading


class MemoryStore:
    """Keeps rows in a list. For tests, notebooks and local debugging."""

    def __init__(self):
        self.spans: list[dict] = []
        self.batch_sizes: list[int] = []
        self._lock = threading.Lock()

    def write_spans(self, spans):
        with self._lock:
            self.spans.extend(spans)
            self.batch_sizes.append(len(spans))
