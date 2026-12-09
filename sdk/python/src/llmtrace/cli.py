"""llmtrace command line: print or apply the span table definitions.

    llmtrace ddl postgres [--table obs.llm_spans]       # review, or hand to your migration tool
    llmtrace migrate postgres --dsn postgresql://...    # or set LLMTRACE_DSN
    llmtrace migrate mysql --url mysql://...
    llmtrace migrate mongo --url mongodb://... --ttl-days 30
"""
from __future__ import annotations

import argparse
import os
import sys

from .stores.schema import mysql_ddl, postgres_ddl, render

_DDL = {"postgres": postgres_ddl, "mysql": mysql_ddl}


def _parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(prog="llmtrace", description=__doc__.split("\n")[0])
    sub = p.add_subparsers(dest="command", required=True)

    ddl = sub.add_parser("ddl", help="print CREATE TABLE / CREATE INDEX statements")
    ddl.add_argument("database", choices=sorted(_DDL))
    ddl.add_argument("--table", default="llm_spans")

    mig = sub.add_parser("migrate", help="create the table and indexes if they do not exist")
    mig.add_argument("database", choices=["postgres", "mysql", "mongo"])
    mig.add_argument("--dsn", "--url", dest="url", default=os.environ.get("LLMTRACE_DSN"),
                     help="connection URL (default: $LLMTRACE_DSN)")
    mig.add_argument("--table", default="llm_spans", help="SQL table (postgres, mysql)")
    mig.add_argument("--database-name", default="llmtrace", help="database (mongo)")
    mig.add_argument("--collection", default="llm_spans", help="collection (mongo)")
    mig.add_argument("--ttl-days", type=int, default=None, help="expire spans after N days (mongo)")
    return p


def _migrate(args) -> str:
    if not args.url:
        raise ValueError("give --dsn/--url or set LLMTRACE_DSN")
    if args.database == "postgres":
        from .stores.postgres import PostgresStore

        store = PostgresStore.from_dsn(args.url, table=args.table, min_size=1, max_size=1)
        where = args.table
    elif args.database == "mysql":
        from .stores.mysql import MySQLStore

        store = MySQLStore.from_url(args.url, table=args.table)
        where = args.table
    else:
        from .stores.mongo import MongoStore

        store = MongoStore.from_url(args.url, database=args.database_name,
                                    collection=args.collection, ttl_days=args.ttl_days)
        where = f"{args.database_name}.{args.collection}"
    try:
        store.migrate()
    finally:
        if args.database == "mongo":
            store.client.close()
        else:
            store.shutdown()
    return f"llmtrace: {args.database} {where} is ready"


def main(argv: list[str] | None = None) -> int:
    args = _parser().parse_args(argv)
    try:
        if args.command == "ddl":
            sys.stdout.write(render(_DDL[args.database](args.table)))
        else:
            print(_migrate(args))
    except ValueError as e:
        print(f"llmtrace: error: {e}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
