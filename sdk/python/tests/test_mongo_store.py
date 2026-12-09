"""MongoDB adapter. Uses mongomock by default; set LLMTRACE_TEST_MONGO_URL to run against a real server."""
import os
import uuid
from decimal import Decimal

import pytest
from bson.decimal128 import Decimal128

from helpers import row
from llmtrace.stores.mongo import MongoStore, to_document


def make_client():
    url = os.environ.get("LLMTRACE_TEST_MONGO_URL")
    if url:
        import pymongo
        return pymongo.MongoClient(url)
    mongomock = pytest.importorskip("mongomock")
    return mongomock.MongoClient()


@pytest.fixture
def store():
    client = make_client()
    s = MongoStore(client, database=f"llmtrace_test_{uuid.uuid4().hex[:8]}")
    s.migrate()
    yield s
    client.drop_database(s.collection.database.name)


def test_documents_use_the_span_id_as_id_and_decimal128_for_cost():
    r = row()
    doc = to_document(r)
    assert doc["_id"] == r["span_id"]
    assert doc["cost_usd"] == Decimal128(Decimal("0.0090544"))
    assert "input_ref" not in doc  # empty fields are left out


def test_a_retried_batch_does_not_duplicate_documents(store):
    batch = [row(), row()]
    store.write_spans(batch)
    store.write_spans(batch)
    assert store.collection.count_documents({}) == 2


def test_new_documents_in_a_partly_duplicate_batch_are_still_written(store):
    first = row()
    store.write_spans([first])
    store.write_spans([first, row()])
    assert store.collection.count_documents({}) == 2


def test_migrate_creates_the_query_indexes(store):
    names = set(store.collection.index_information())
    assert {"project_trace", "project_time", "project_user_time"} <= names


class RaisingCollection:
    def __init__(self, details):
        self.details = details

    def insert_many(self, docs, ordered):
        from pymongo.errors import BulkWriteError
        raise BulkWriteError(self.details)


def store_raising(details):
    s = MongoStore({"db": {"spans": None}}, database="db", collection="spans")
    s.collection = RaisingCollection(details)
    return s


def test_errors_other_than_duplicates_are_raised_so_the_batch_is_retried():
    with pytest.raises(Exception):
        store_raising({"writeErrors": [{"code": 11000}, {"code": 121}]}).write_spans([row()])


def test_a_write_concern_error_is_raised_even_when_the_rest_are_duplicates():
    with pytest.raises(Exception):
        store_raising({"writeErrors": [{"code": 11000}],
                       "writeConcernErrors": [{"code": 64}]}).write_spans([row()])


def test_a_batch_that_only_hit_duplicates_is_a_success():
    store_raising({"writeErrors": [{"code": 11000}], "writeConcernErrors": []}).write_spans([row()])
