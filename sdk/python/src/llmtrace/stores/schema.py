"""Table definitions for the SQL stores, shared by the adapters and the `llmtrace` CLI.

Every store holds the columns in llmtrace.prepare.COLUMNS, keyed on (project_id, span_id)
so a retried batch can never create a duplicate row.
"""
from __future__ import annotations

import re

_IDENT = re.compile(r"[A-Za-z_][A-Za-z0-9_]{0,62}")


def validate_table(name: str) -> str:
    """Accept `table` or `schema.table` made of plain identifiers; table names are put into SQL text."""
    parts = name.split(".")
    if not 1 <= len(parts) <= 2 or not all(_IDENT.fullmatch(p) for p in parts):
        raise ValueError(f"invalid table name {name!r}: use letters, digits and _, optionally schema.table")
    return name


def base_name(table: str) -> str:
    """Index names are unqualified: they live in the table's schema."""
    return table.split(".")[-1]


def postgres_ddl(table: str = "llm_spans") -> list[str]:
    t = validate_table(table)
    b = base_name(t)
    return [
        f"""CREATE TABLE IF NOT EXISTS {t} (
    project_id          text        NOT NULL,
    trace_id            uuid        NOT NULL,
    span_id             uuid        NOT NULL,
    parent_span_id      uuid,
    type                text        NOT NULL,
    name                text        NOT NULL,
    start_time          timestamptz NOT NULL,
    end_time            timestamptz,
    first_token_at      timestamptz,
    status              text        NOT NULL,
    error               text,
    provider            text,
    model               text,
    input_tokens        integer,
    cache_read_tokens   integer,
    cache_write_tokens  integer,
    output_tokens       integer,
    reasoning_tokens    integer,
    cost_usd            numeric(18,10),
    cost_source         text,
    price_table_version text,
    user_id             text,
    session_id          text,
    tags                text[]      NOT NULL DEFAULT '{{}}',
    input               jsonb,
    output              jsonb,
    input_ref           text,
    output_ref          text,
    usage_raw           jsonb,
    attributes          jsonb       NOT NULL DEFAULT '{{}}',
    PRIMARY KEY (project_id, span_id)
)""",
        f"CREATE INDEX IF NOT EXISTS {b}_trace ON {t} (project_id, trace_id)",
        f"CREATE INDEX IF NOT EXISTS {b}_time ON {t} (project_id, start_time DESC)",
        f"CREATE INDEX IF NOT EXISTS {b}_user ON {t} (project_id, user_id, start_time DESC)"
        " WHERE user_id IS NOT NULL",
        f"CREATE INDEX IF NOT EXISTS {b}_session ON {t} (project_id, session_id, start_time DESC)"
        " WHERE session_id IS NOT NULL",
    ]


def mysql_ddl(table: str = "llm_spans") -> list[str]:
    t = validate_table(table)
    b = base_name(t)
    return [
        f"""CREATE TABLE IF NOT EXISTS {t} (
    project_id          VARCHAR(128)   NOT NULL,
    trace_id            CHAR(36)       NOT NULL,
    span_id             CHAR(36)       NOT NULL,
    parent_span_id      CHAR(36)       NULL,
    type                VARCHAR(32)    NOT NULL,
    name                VARCHAR(255)   NOT NULL,
    start_time          DATETIME(6)    NOT NULL,
    end_time            DATETIME(6)    NULL,
    first_token_at      DATETIME(6)    NULL,
    status              VARCHAR(16)    NOT NULL,
    error               TEXT           NULL,
    provider            VARCHAR(64)    NULL,
    model               VARCHAR(255)   NULL,
    input_tokens        INT            NULL,
    cache_read_tokens   INT            NULL,
    cache_write_tokens  INT            NULL,
    output_tokens       INT            NULL,
    reasoning_tokens    INT            NULL,
    cost_usd            DECIMAL(18,10) NULL,
    cost_source         VARCHAR(16)    NULL,
    price_table_version VARCHAR(64)    NULL,
    user_id             VARCHAR(255)   NULL,
    session_id          VARCHAR(255)   NULL,
    tags                JSON           NULL,
    input               JSON           NULL,
    output              JSON           NULL,
    input_ref           VARCHAR(1024)  NULL,
    output_ref          VARCHAR(1024)  NULL,
    usage_raw           JSON           NULL,
    attributes          JSON           NULL,
    PRIMARY KEY (project_id, span_id),
    KEY {b}_trace (project_id, trace_id),
    KEY {b}_time (project_id, start_time),
    KEY {b}_user (project_id, user_id, start_time),
    KEY {b}_session (project_id, session_id, start_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci""",
    ]


def render(statements: list[str]) -> str:
    return ";\n\n".join(statements) + ";\n"
