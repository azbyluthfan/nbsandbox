# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""nbsandbox.sql, stream and connections against a stand-in fetcher (make runner-test).

The stand-in speaks the fetcher contract (docs/project/plan-data-access.md): plain
Arrow Flight, a bearer token on every call, a DoGet ticket that is the SQL,
and a "connections" action."""

import json
import os
import sys
import threading
import unittest
from unittest import mock

import pyarrow as pa
import pyarrow.flight as fl

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))

import nbsandbox  # noqa: E402


class _Auth(fl.ServerMiddlewareFactory):
    def start_call(self, info, headers):
        if (headers.get("authorization") or [""])[0] != "Bearer tok":
            raise fl.FlightUnauthenticatedError("a valid fetcher token is needed")


class StandIn(fl.FlightServerBase):
    def __init__(self):
        super().__init__("grpc://127.0.0.1:0", middleware={"auth": _Auth()})
        self.puts = []

    def do_get(self, context, ticket):
        sql = ticket.ticket.decode()
        if "refuse" in sql:
            raise fl.FlightServerError("refused: query() isn't allowed")
        n = 100_000 if "big" in sql else 3
        t = pa.table({"n": pa.array(range(n), pa.int64()), "region": pa.array(["eu"] * n)})
        return fl.RecordBatchStream(pa.RecordBatchReader.from_batches(t.schema, t.to_batches(max_chunksize=40_000)))

    def do_action(self, context, action):
        yield fl.Result(json.dumps([{"name": "crm", "type": "postgresql"}]).encode())

    def do_put(self, context, descriptor, reader, writer):
        cmd = json.loads(descriptor.command)
        t = reader.read_all()
        self.puts.append((cmd, t))
        if cmd["name"] == "ro":
            raise fl.FlightServerError("refused: ro is read-only")
        writer.write(pa.py_buffer(json.dumps({"rows": t.num_rows, "bytes": t.nbytes,
                                               "target": cmd.get("table") or cmd.get("path")}).encode()))


class DataTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = StandIn()
        threading.Thread(target=cls.server.serve, daemon=True).start()
        cls.addr = f"grpc://127.0.0.1:{cls.server.port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()

    def setUp(self):
        nbsandbox._flight.clear()
        self.addCleanup(nbsandbox._flight.clear)

    def env(self, token="tok"):
        p = mock.patch.dict(os.environ, {"NBSANDBOX_FETCHER": self.addr, "NBSANDBOX_FETCHER_TOKEN": token})
        p.start()
        self.addCleanup(p.stop)

    def test_sql(self):
        self.env()
        df = nbsandbox.sql("SELECT n, region FROM crm.orders")
        self.assertEqual(list(df.columns), ["n", "region"])
        self.assertEqual(df["n"].tolist(), [0, 1, 2])

    def test_stream(self):
        self.env()
        batches = list(nbsandbox.stream("SELECT * FROM big"))
        self.assertGreater(len(batches), 1)
        self.assertTrue(all(isinstance(b, pa.RecordBatch) for b in batches))
        self.assertEqual(sum(b.num_rows for b in batches), 100_000)

    def test_connections(self):
        self.env()
        self.assertEqual(nbsandbox.connections(), [{"name": "crm", "type": "postgresql"}])

    def test_refused(self):
        self.env()
        with self.assertRaises(nbsandbox.QueryError) as e:
            nbsandbox.sql("SELECT * FROM query('refuse')")
        self.assertIn("refused: query() isn't allowed", str(e.exception))
        self.assertNotIn("gRPC", str(e.exception))
        with self.assertRaises(nbsandbox.QueryError):
            list(nbsandbox.stream("refuse"))

    def test_wrong_token(self):
        self.env(token="nope")
        with self.assertRaises(nbsandbox.QueryError):
            nbsandbox.sql("SELECT 1")
        with self.assertRaises(nbsandbox.QueryError):
            nbsandbox.connections()

    def test_fetcher_gone(self):
        import socket

        with socket.socket() as sock:  # a port nothing listens on
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        with mock.patch.dict(os.environ, {"NBSANDBOX_FETCHER": f"grpc://127.0.0.1:{port}", "NBSANDBOX_FETCHER_TOKEN": "tok"}):
            for call in (lambda: nbsandbox.sql("SELECT 1"), lambda: list(nbsandbox.stream("SELECT 1")), nbsandbox.connections):
                with self.assertRaises(nbsandbox.QueryError) as e:
                    call()
                self.assertIn("the fetcher can't be reached", str(e.exception))
                self.assertNotIn("127.0.0.1", str(e.exception))

    def test_write_file_and_append(self):
        import pandas as pd

        self.env()
        self.server.puts.clear()
        df = pd.DataFrame({"id": [1, 2], "score": [0.5, 0.7]}, index=[10, 11])
        done = nbsandbox.write_file(df, "lake", "exports/daily.parquet", key="2026-12-16")
        self.assertEqual(done, {"rows": 2, "bytes": done["bytes"], "target": "exports/daily.parquet"})
        cmd, t = self.server.puts[-1]
        self.assertEqual(cmd, {"op": "write_file", "name": "lake", "path": "exports/daily.parquet", "key": "2026-12-16"})
        self.assertEqual(t.column_names, ["id", "score"])  # not the index
        done = nbsandbox.append(pa.table({"id": [3]}), "crm", "public.scores")
        self.assertEqual(done["rows"], 1)
        self.assertEqual(self.server.puts[-1][0], {"op": "append", "name": "crm", "table": "public.scores"})

    def test_keyed_append_and_upsert(self):
        self.env()
        self.server.puts.clear()
        nbsandbox.append(pa.table({"id": [3]}), "crm", "public.scores", key=["id"])
        self.assertEqual(self.server.puts[-1][0], {"op": "append", "name": "crm", "table": "public.scores", "key": ["id"]})
        nbsandbox.append(pa.table({"id": [3]}), "crm", "public.scores", key="id")
        self.assertEqual(self.server.puts[-1][0]["key"], "id")
        done = nbsandbox.upsert(pa.table({"id": [3], "day": ["d"]}), "crm", "public.scores", key=("id", "day"))
        self.assertEqual(done["rows"], 1)
        self.assertEqual(self.server.puts[-1][0], {"op": "upsert", "name": "crm", "table": "public.scores", "key": ["id", "day"]})
        with self.assertRaisesRegex(TypeError, "key is the column"):
            nbsandbox.upsert(pa.table({"id": [3]}), "crm", "public.scores", None)
        for bad in (5, [], [1], {"id": 1}):
            with self.assertRaisesRegex(TypeError, "key must be a column's name"):
                nbsandbox.append(pa.table({"id": [3]}), "crm", "public.scores", key=bad)
        self.assertEqual(len(self.server.puts), 3)

    def test_create_table(self):
        import pandas as pd

        self.env()
        self.server.puts.clear()
        df = pd.DataFrame({"id": [1, 2], "score": [0.5, 0.7]})
        done = nbsandbox.create_table(df, "crm", "reports.daily", key=["id"])
        cmd, t = self.server.puts[-1]
        self.assertEqual(cmd, {"op": "create_table", "name": "crm", "table": "reports.daily", "key": ["id"]})
        # The columns only: no rows go to the fetcher.
        self.assertEqual((t.column_names, t.num_rows), (["id", "score"], 0))
        self.assertEqual(done["rows"], 0)
        nbsandbox.create_table(df, "crm", "reports.daily")
        self.assertNotIn("key", self.server.puts[-1][0])
        # A key column with nulls in the data: refused before anything is sent.
        with self.assertRaisesRegex(nbsandbox.WriteError, "key column id has 1 null in the data"):
            nbsandbox.create_table(pd.DataFrame({"id": [1, None]}), "crm", "reports.daily", key="id")
        with self.assertRaisesRegex(TypeError, "key must be a column's name"):
            nbsandbox.create_table(df, "crm", "reports.daily", key=5)
        self.assertEqual(len(self.server.puts), 2)

    def test_write_refused(self):
        self.env()
        with self.assertRaises(nbsandbox.WriteError) as e:
            nbsandbox.append(pa.table({"id": [3]}), "ro", "public.scores")
        self.assertIn("refused: ro is read-only", str(e.exception))
        self.assertNotIn("gRPC", str(e.exception))
        self.assertIsInstance(e.exception, nbsandbox.QueryError)
        with self.assertRaisesRegex(TypeError, "DataFrame or a pyarrow Table"):
            nbsandbox.append([{"id": 1}], "crm", "public.scores")
        with self.assertRaisesRegex(TypeError, "key must be a string"):
            nbsandbox.write_file(pa.table({"id": [3]}), "lake", "exports/x.csv", key=5)
        nbsandbox._flight.clear()
        self.env(token="nope")
        with self.assertRaises(nbsandbox.WriteError):
            nbsandbox.append(pa.table({"id": [3]}), "crm", "public.scores")

    def test_no_fetcher(self):
        with mock.patch.dict(os.environ, {"NBSANDBOX_FETCHER": ""}):
            with self.assertRaisesRegex(nbsandbox.QueryError, "binds no names"):
                nbsandbox.sql("SELECT 1")
        with self.assertRaises(TypeError):
            self.env()
            nbsandbox.sql("")


if __name__ == "__main__":
    unittest.main()
