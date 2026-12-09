"""Database adapters. Drivers are imported lazily, so only the one you use must be installed."""
from .base import TraceStore
from .memory import MemoryStore


def __getattr__(name):
    if name == "PostgresStore":
        from .postgres import PostgresStore
        return PostgresStore
    if name == "MongoStore":
        from .mongo import MongoStore
        return MongoStore
    if name == "MySQLStore":
        from .mysql import MySQLStore
        return MySQLStore
    if name == "JsonlStore":
        from .jsonl import JsonlStore
        return JsonlStore
    raise AttributeError(name)


__all__ = ["TraceStore", "MemoryStore", "PostgresStore", "MongoStore", "MySQLStore", "JsonlStore"]
