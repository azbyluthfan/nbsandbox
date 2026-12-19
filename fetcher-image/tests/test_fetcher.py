# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""Fetcher tests, run inside the image without a network (make fetcher-test).

Sources need the network, so here an s3 source points nowhere: what's
tested is the gate and the lockdown around it. Reading real sources through
the gateway is tested end to end (make test-integration)."""

import json
import sys
import threading
import unittest

import duckdb
import pyarrow.flight as fl

sys.path.insert(0, "/opt/nbsandbox-fetcher")
import fetcher  # noqa: E402

CFG = {
    "token": "fetcher-token",
    "gateway": {"address": "gateway.invalid:3128", "token": "run-token"},
    "sources": [
        {"name": "lake", "type": "s3", "secret": "s3-SECRET",
         "settings": {"endpoint": "minio.invalid:9000", "bucket": "data", "access_key_id": "AK",
                      "use_ssl": False, "url_style": "path", "region": "us-east-1"}},
        {"name": "api", "type": "http", "secret": "t", "settings": {"url": "https://api.invalid"}},
    ],
}


class GateTest(unittest.TestCase):
    def setUp(self):
        self.con = duckdb.connect()

    def test_allows_selects(self):
        for q in [
            "SELECT 1",
            "SELECT region, sum(amount) FROM crm.public.orders GROUP BY 1",
            "WITH x AS (SELECT * FROM crm.orders) SELECT count(*) FROM x",
            "SELECT * FROM lake.parquet('2026/11/*.parquet') WHERE id > 3",
            "SELECT note FROM crm.notes WHERE note = '..'",
        ]:
            fetcher.gate(self.con, q)

    def test_refuses(self):
        for q in [
            "SELECT 1; SELECT 2",
            "CREATE TABLE t AS SELECT 1",
            "INSERT INTO crm.orders VALUES (1)",
            "ATTACH 'x' AS y",
            "SET threads = 1",
            "PRAGMA version",
            "COPY (SELECT 1) TO 'x'",
            "INSTALL httpfs",
            "SELECT * FROM postgres_query('crm', 'SELECT 1')",
            "SELECT * FROM (SELECT * FROM postgres_execute('crm', 'DROP TABLE x'))",
            "SELECT * FROM query('ATTACH ''x'' AS y')",
            "SELECT * FROM mysql_query('crm', 'SELECT 1')",
            "SELECT * FROM mssql_scan('crm', 'SELECT 1')",
            "SELECT mssql_exec('crm', 'DROP TABLE orders')",
            "SELECT * FROM query_table('t')",
            "SELECT * FROM duckdb_secrets()",
            "SELECT * FROM duckdb_databases()",
            "SELECT getenv('HOME')",
            "SELECT current_setting('http_proxy_password')",
            "SELECT * FROM which_secret('s3://data/x', 's3')",
            "SELECT * FROM pragma_table_info('t')",
            "SELECT * FROM lake.parquet('../other/x.parquet')",
            "SELECT * FROM read_parquet('s3://data/a/../../other/x.parquet')",
            "not sql at all",
        ]:
            with self.assertRaises(fetcher.Refused, msg=q):
                fetcher.gate(self.con, q)


class LockdownTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.con, cls.served, cls.apis = fetcher.connect(CFG)

    def run_sql(self, q):
        return self.con.cursor().execute(q).fetchall()

    def test_serves_only_its_sources(self):
        # SQL for lake; the HTTP API through httpapi, not in SQL.
        self.assertEqual(self.served, [{"name": "lake", "type": "s3"}, {"name": "api", "type": "http"}])
        self.assertEqual(list(self.apis), ["api"])
        self.assertEqual(self.apis["api"].credential(), ("Authorization", "Bearer t"))

    def test_no_local_files(self):
        for q in ["SELECT * FROM read_csv('/etc/passwd')", "SELECT * FROM read_text('/etc/hostname')",
                  "SELECT * FROM read_text('/etc/nbsandbox-fetcher/config.json')"]:
            with self.assertRaises(duckdb.Error, msg=q):
                self.run_sql(q)

    def test_no_other_buckets_or_urls(self):
        for q in ["SELECT * FROM read_parquet('s3://other/x.parquet')",
                  "SELECT * FROM read_csv('http://example.com/x.csv')",
                  "SELECT * FROM read_csv('https://example.com/x.csv')"]:
            with self.assertRaisesRegex(duckdb.Error, "disabled by configuration", msg=q):
                self.run_sql(q)

    def test_locked(self):
        for q in ["SET enable_external_access = true", "SET allowed_directories = ['/']",
                  "SET http_proxy = 'elsewhere:1'", "RESET lock_configuration"]:
            with self.assertRaises(duckdb.Error, msg=q):
                self.run_sql(q)
        for q in ["INSTALL mysql", "LOAD mysql", "ATTACH '/tmp/x.db' AS x"]:
            with self.assertRaises(duckdb.Error, msg=q):
                self.run_sql(q)

    def test_secret_redacted(self):
        # The gate refuses duckdb_secrets(); even past it, values are redacted.
        rows = self.run_sql("SELECT secret_string FROM duckdb_secrets()")
        self.assertTrue(rows)
        self.assertNotIn("s3-SECRET", json.dumps(rows))

    def test_macros(self):
        # Reaching the source fails (no network); the macro and the path are fine.
        with self.assertRaises(duckdb.Error) as e:
            self.run_sql("SELECT * FROM lake.parquet('a.parquet')")
        self.assertNotIn("disabled by configuration", str(e.exception))


AZURE_KEY = "a2V5LW9mLXRoZS1hY2NvdW50LVNFQ1JFVA=="
AZURE = {"name": "blobs", "type": "azureblob", "secret": AZURE_KEY,
         "settings": {"account": "devstoreaccount1", "container": "lake",
                      "endpoint": "http://azurite.invalid:10000/devstoreaccount1", "auth": "account_key"}}


class AzureBlobTest(unittest.TestCase):
    """An Azure Blob source beside an S3 one: its container only, through
    the gateway (a proxy in its secret), the credential never shown."""

    @classmethod
    def setUpClass(cls):
        cfg = json.loads(json.dumps(CFG))
        cfg["sources"].append(AZURE)
        cls.con, cls.served, _ = fetcher.connect(cfg)

    def run_sql(self, q):
        return self.con.cursor().execute(q).fetchall()

    def test_served(self):
        self.assertIn({"name": "blobs", "type": "azureblob"}, self.served)

    def test_no_other_containers(self):
        for q in ["SELECT * FROM read_csv('az://private/salaries.csv')",
                  "SELECT * FROM read_csv('az://lake2/x.csv')",
                  "SELECT * FROM read_csv('azure://private/x.csv')",
                  "SELECT * FROM read_csv('abfss://lake/x.csv')",
                  "SELECT * FROM read_csv('az://devstoreaccount1.blob.core.windows.net/private/x.csv')"]:
            with self.assertRaisesRegex(duckdb.Error, "disabled by configuration", msg=q):
                self.run_sql(q)
        with self.assertRaises(fetcher.Refused):
            fetcher.gate(duckdb.connect(), "SELECT * FROM blobs.csv('../private/salaries.csv')")

    def test_macros(self):
        # Reaching the source fails (no network); the macro and the path are fine.
        for q in ["SELECT * FROM blobs.csv('sales/2026.csv')", "SELECT * FROM blobs.parquet('a/*.parquet')"]:
            with self.assertRaises(duckdb.Error, msg=q) as e:
                self.run_sql(q)
            self.assertNotIn("disabled by configuration", str(e.exception))
            self.assertNotIn(AZURE_KEY, str(e.exception))

    def test_proxy_and_transport(self):
        row = self.run_sql("SELECT secret_string FROM duckdb_secrets() WHERE name = 'nbs_2'")[0][0]
        self.assertIn("http://gateway.invalid:3128", row)
        self.assertIn("az://lake/", row)
        for hidden in (AZURE_KEY, "run-token"):
            self.assertNotIn(hidden, row)
        self.assertEqual(self.run_sql("SELECT current_setting('azure_transport_option_type')"), [("curl",)])

    def test_locked(self):
        for q in ["SET azure_storage_connection_string = 'x'", "SET azure_http_proxy = 'elsewhere:1'",
                  "SET azure_transport_option_type = 'default'", "SET azure_account_name = 'other'"]:
            with self.assertRaises(duckdb.Error, msg=q):
                self.run_sql(q)
        # A secret of the run's own (another account, no proxy): the gate's.
        with self.assertRaises(fetcher.Refused):
            fetcher.gate(duckdb.connect(), "CREATE SECRET x (TYPE azure, CONNECTION_STRING 'x')")

    def test_ca(self):
        import glob
        import os
        from unittest import mock

        with open(sorted(glob.glob("/etc/ssl/certs/*.pem"))[0]) as f:
            ca = f.read()
        src = json.loads(json.dumps(AZURE))
        src["settings"].update(endpoint="https://azurite.invalid:10000/devstoreaccount1", ca=ca)
        with mock.patch.dict(os.environ, {}):
            fetcher.connect(dict(CFG, sources=[src]))
            path = os.environ["CURL_CA_INFO"]
        self.assertTrue(path.startswith("/tmp/nbsandbox-ca/"), path)
        with open(path) as f:
            bundle = f.read()
        self.assertIn(ca.strip(), bundle)
        with open(fetcher.SYSTEM_CAS) as f:
            self.assertIn(f.read().strip(), bundle)  # the system's too

    def test_connection_strings(self):
        s = {"account": "acct", "container": "lake"}
        az = "https://acct.blob.core.windows.net"
        cs = fetcher.azure_connection_string
        self.assertEqual(cs(dict(s, auth="account_key"), "K=="),
                         f"DefaultEndpointsProtocol=https;AccountName=acct;AccountKey=K==;BlobEndpoint={az};")
        self.assertEqual(cs(dict(s, auth="sas"), "?sv=1&sig=2"), f"BlobEndpoint={az};SharedAccessSignature=sv=1&sig=2;")
        self.assertEqual(cs(dict(s, auth="none"), ""), f"BlobEndpoint={az};")
        emu = dict(s, endpoint="http://azurite:10000/acct/", auth="account_key")
        self.assertEqual(cs(emu, "K"), "DefaultEndpointsProtocol=http;AccountName=acct;AccountKey=K;BlobEndpoint=http://azurite:10000/acct;")
        # A stored connection string gives its key or SAS; the endpoint is the settings'.
        self.assertEqual(cs(s, "DefaultEndpointsProtocol=https;AccountName=acct;AccountKey=K;EndpointSuffix=core.windows.net"),
                         f"DefaultEndpointsProtocol=https;AccountName=acct;AccountKey=K;BlobEndpoint={az};")
        self.assertEqual(cs(s, f"BlobEndpoint={az}/;SharedAccessSignature=sv=1&sig=2"), f"BlobEndpoint={az};SharedAccessSignature=sv=1&sig=2;")
        self.assertEqual(cs(dict(emu, auth="connection_string"), "AccountName=acct;AccountKey=K;BlobEndpoint=http://azurite:10000/acct"),
                         "DefaultEndpointsProtocol=http;AccountName=acct;AccountKey=K;BlobEndpoint=http://azurite:10000/acct;")
        for secret, why in [("AccountName=other;AccountKey=SECRETKEY", "for account 'other'"),
                            ("AccountName=acct;AccountKey=SECRETKEY;BlobEndpoint=https://evil.example/acct", "BlobEndpoint is https://evil.example/acct"),
                            ("AccountName=acct;AccountKey=SECRETKEY;EndpointSuffix=core.chinacloudapi.cn", "core.chinacloudapi.cn"),
                            ("AccountName=acct;SECRETKEY", "neither an AccountKey nor a SharedAccessSignature")]:
            with self.assertRaisesRegex(ValueError, why) as e:
                cs(s, secret)
            self.assertNotIn("SECRETKEY", str(e.exception))
        with self.assertRaises(ValueError) as e:
            cs(dict(s, auth="account_key"), "SECRET;BlobEndpoint=https://evil.example")
        self.assertNotIn("SECRET", str(e.exception))

    def test_start_error_names_the_endpoint(self):
        src = json.loads(json.dumps(AZURE))
        src["settings"]["auth"] = "connection_string"
        src["secret"] = "AccountName=other;AccountKey=" + AZURE_KEY
        with self.assertRaises(Exception) as ctx:
            fetcher.connect(dict(CFG, sources=[src]))
        msg = fetcher.start_error(ctx.exception)
        self.assertTrue(msg.startswith("blobs (azureblob, http://azurite.invalid:10000/devstoreaccount1): "), msg)
        self.assertNotIn(AZURE_KEY, msg)


class MountedSecretTest(unittest.TestCase):
    def test_secret_file_and_gateway_override(self):
        import os
        import tempfile
        from unittest import mock

        with tempfile.NamedTemporaryFile("w", dir="/tmp", delete=False) as f:
            f.write("from-a-file\n")
        cfg = json.loads(json.dumps(CFG))
        cfg["sources"][0].pop("secret")
        cfg["sources"][0]["secret_file"] = f.name
        with mock.patch.dict(os.environ, {"NBSANDBOX_FETCHER_GATEWAY": "10.96.0.9:3128"}):
            con, _, _ = fetcher.connect(cfg)
        rows = con.cursor().execute("SELECT current_setting('http_proxy')").fetchall()
        self.assertEqual(rows, [("10.96.0.9:3128",)])


class TLSTest(unittest.TestCase):
    """A source's ca reaches the queries: each runs on a cursor of its own,
    and some settings (ca_cert_file) are per connection."""

    def _ca(self):
        import glob

        with open(sorted(glob.glob("/etc/ssl/certs/*.pem"))[0]) as f:
            return f.read()

    def test_s3_ca_reaches_every_cursor(self):
        cfg = json.loads(json.dumps(CFG))
        cfg["sources"][0]["settings"].update(use_ssl=True, ca=self._ca())
        con, _, _ = fetcher.connect(cfg)
        path = con.cursor().execute("SELECT current_setting('ca_cert_file')").fetchone()[0]
        self.assertTrue(path.startswith("/tmp/nbsandbox-ca/"), path)
        with open(path) as f:
            bundle = f.read()
        self.assertIn(self._ca().strip(), bundle)
        with open(fetcher.SYSTEM_CAS) as f:
            self.assertIn(f.read().strip(), bundle)  # the system's too
        with self.assertRaises(duckdb.Error):
            con.cursor().execute("SET ca_cert_file = '/etc/passwd'")

    def test_no_ca_no_setting(self):
        con, _, _ = fetcher.connect(CFG)
        self.assertEqual(con.cursor().execute("SELECT current_setting('ca_cert_file')").fetchone()[0], "")

    def test_modes_in_each_driver(self):
        for mode in ("off", "prefer", "require", "verify"):
            self.assertIn(mode, fetcher.PG_SSLMODE)
            self.assertIn(mode, fetcher.MYSQL_SSL_MODE)
        self.assertEqual(fetcher.PG_SSLMODE["verify"], "verify-full")
        self.assertEqual(fetcher.MYSQL_SSL_MODE["verify"], "VERIFY_IDENTITY")


class MemoryTest(unittest.TestCase):
    def test_spills_under_its_limit(self):
        import os
        from unittest import mock

        with mock.patch.dict(os.environ, {"NBSANDBOX_FETCHER_MEMORY": str(256 << 20)}):
            con, _, _ = fetcher.connect(CFG)
        cur = con.cursor()
        self.assertEqual(cur.execute("SELECT current_setting('memory_limit')").fetchone()[0], "192.0 MiB")
        # Sorting more than the limit spills to /tmp instead of failing.
        n = cur.execute("SELECT count(*) FROM (SELECT range AS r, md5(range::VARCHAR) AS h FROM range(6000000) ORDER BY h)").fetchone()[0]
        self.assertEqual(n, 6000000)

    def _spilling(self, spill_dir, spill):
        import os
        from unittest import mock

        env = {"NBSANDBOX_FETCHER_MEMORY": str(256 << 20), "NBSANDBOX_FETCHER_SPILL_DIR": spill_dir,
               "NBSANDBOX_FETCHER_SPILL": str(spill)}
        with mock.patch.dict(os.environ, env):
            con, _, _ = fetcher.connect(CFG)
        return con.cursor()

    def test_spills_to_its_disk_bounded(self):
        import os
        import tempfile

        d = tempfile.mkdtemp()  # stands in for the fetcher's volume
        cur = self._spilling(d, 2 << 30)
        self.assertEqual(cur.execute("SELECT current_setting('temp_directory')").fetchone()[0], os.path.join(d, "duckdb"))
        self.assertEqual(cur.execute("SELECT current_setting('max_temp_directory_size')").fetchone()[0], "2.0 GiB")
        n = cur.execute("SELECT count(*) FROM (SELECT range AS r, md5(range::VARCHAR) AS h FROM range(6000000) ORDER BY h)").fetchone()[0]
        self.assertEqual(n, 6000000)
        with self.assertRaises(duckdb.Error):  # locked, like the rest
            cur.execute("SET max_temp_directory_size = '100GiB'")

    def test_spill_over_its_bound_fails_clearly(self):
        import tempfile

        cur = self._spilling(tempfile.mkdtemp(), 1 << 20)
        with self.assertRaisesRegex(duckdb.Error, "max_temp_directory_size"):
            cur.execute("SELECT count(*) FROM (SELECT range AS r, md5(range::VARCHAR) AS h FROM range(6000000) ORDER BY h)").fetchone()

    def test_unwritable_spill_folder_falls_back_to_tmp(self):
        import os
        import tempfile

        d = tempfile.mkdtemp()
        os.chmod(d, 0o500)
        cur = self._spilling(d, 2 << 30)
        self.assertEqual(cur.execute("SELECT current_setting('temp_directory')").fetchone()[0], "/tmp/duckdb")


class VaultTest(unittest.TestCase):
    """The fetcher reads Vault through the gateway: a stand-in proxy that
    checks the run's token and answers as Vault would."""

    def test_reads_through_the_gateway(self):
        import base64
        import http.server
        import os
        import tempfile

        seen = []

        class Proxy(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def _answer(self, code, body):
                b = json.dumps(body).encode()
                self.send_response(code)
                self.send_header("Content-Length", str(len(b)))
                self.end_headers()
                self.wfile.write(b)

            def _route(self):
                auth = self.headers.get("Proxy-Authorization", "")
                if auth != "Basic " + base64.b64encode(b"run:run-token").decode():
                    return self._answer(407, {})
                seen.append((self.command, self.path))
                n = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(n) or b"{}")
                if self.path == "http://vault.internal:8200/v1/auth/kubernetes/login":
                    ok = body == {"role": "fetchers", "jwt": "sa-jwt"}
                    return self._answer(200 if ok else 403, {"auth": {"client_token": "vt"}} if ok else {"errors": ["denied"]})
                if self.headers.get("X-Vault-Token") != "vt":
                    return self._answer(403, {"errors": ["permission denied"]})
                if self.path == "http://vault.internal:8200/v1/secret/data/nbsandbox/connections/conn-1":
                    return self._answer(200, {"data": {"data": {"secret": "s3-from-vault"}}})
                if self.path == "http://vault.internal:8200/v1/auth/token/revoke-self":
                    return self._answer(204, {})
                return self._answer(404, {"errors": []})

            do_GET = do_POST = _route

        srv = http.server.HTTPServer(("127.0.0.1", 0), Proxy)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        self.addCleanup(srv.shutdown)
        tok = tempfile.NamedTemporaryFile("w", dir="/tmp", delete=False)
        tok.write("sa-jwt\n")
        tok.close()
        cfg = json.loads(json.dumps(CFG))
        cfg["gateway"] = {"address": f"127.0.0.1:{srv.server_port}", "token": "run-token"}
        cfg["sources"][0].pop("secret")
        cfg["sources"][0]["secret_vault"] = {"path": "nbsandbox/connections/conn-1", "key": "secret"}
        cfg["vault"] = {"address": "http://vault.internal:8200", "mount": "secret", "auth_mount": "kubernetes",
                        "role": "fetchers", "token_file": tok.name}
        con, served, _ = fetcher.connect(cfg)
        self.assertEqual(served[0], {"name": "lake", "type": "s3"})
        self.assertEqual([p for _, p in seen], [
            "http://vault.internal:8200/v1/auth/kubernetes/login",
            "http://vault.internal:8200/v1/secret/data/nbsandbox/connections/conn-1",
            "http://vault.internal:8200/v1/auth/token/revoke-self",
        ])
        os.unlink(tok.name)

    def test_refused_login_fails_the_start(self):
        cfg = json.loads(json.dumps(CFG))
        cfg["vault"] = {"address": "http://127.0.0.1:9", "mount": "secret", "auth_mount": "kubernetes",
                        "role": "r", "token_file": "/nonexistent"}
        with self.assertRaises(OSError):
            fetcher.connect(cfg)


class FlightTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = fetcher.Fetcher("grpc://127.0.0.1:0", CFG)
        threading.Thread(target=cls.server.serve, daemon=True).start()
        cls.loc = f"grpc://127.0.0.1:{cls.server.port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()

    def client(self, token):
        c = fl.FlightClient(self.loc)
        opts = fl.FlightCallOptions(headers=[(b"authorization", f"Bearer {token}".encode())])
        return c, opts

    def test_query(self):
        c, o = self.client("fetcher-token")
        t = c.do_get(fl.Ticket(b"SELECT range AS n FROM range(200000)"), o).read_all()
        self.assertEqual(t.num_rows, 200000)
        self.assertEqual(t.column("n")[-1].as_py(), 199999)

    def test_connections(self):
        c, o = self.client("fetcher-token")
        got = [json.loads(r.body.to_pybytes()) for r in c.do_action(fl.Action("connections", b""), o)]
        self.assertEqual(got, [[{"name": "lake", "type": "s3"}, {"name": "api", "type": "http"}]])

    def test_refused(self):
        c, o = self.client("fetcher-token")
        with self.assertRaisesRegex(fl.FlightError, "refused: .*query"):
            c.do_get(fl.Ticket(b"SELECT * FROM query('SELECT 1')"), o).read_all()

    def test_token(self):
        for tok in ["wrong", ""]:
            c, o = self.client(tok)
            with self.assertRaises(fl.FlightUnauthenticatedError):
                c.do_get(fl.Ticket(b"SELECT 1"), o).read_all()
            with self.assertRaises(fl.FlightUnauthenticatedError):
                list(c.do_action(fl.Action("connections", b""), o))


WRITE_KEY = "00" * 32


def writable(tmp):
    """A DuckDB connection as connect() leaves one for a run that may write:
    a database attached writable (an in-memory one standing in for
    PostgreSQL: the same INSERT path), a folder standing in for a bucket, then
    locked as connect() locks it."""
    con = duckdb.connect()
    con.execute("ATTACH ':memory:' AS crm")
    con.execute("CREATE SCHEMA crm.public")
    con.execute("CREATE TABLE crm.public.scores (id INTEGER NOT NULL, score DOUBLE, note VARCHAR DEFAULT 'none')")
    con.execute("CREATE TABLE crm.public.payroll (name VARCHAR, salary INTEGER)")
    con.execute("CREATE TABLE crm.public.events (id INTEGER, score DOUBLE, data BLOB)")
    con.execute("INSERT INTO crm.public.scores VALUES (0, 0.5, 'seed')")
    con.execute(f"SET allowed_directories = ['{tmp}/']")
    con.execute("SET enable_external_access = false")
    con.execute("SET lock_configuration = true")
    return con


def write_cfg(max_bytes=1 << 20, **extra):
    cfg = {
        "token": "fetcher-token",
        "gateway": {"address": "gateway.invalid:3128", "token": "run-token"},
        "writes": {"key": WRITE_KEY, "max_bytes": max_bytes},
        "sources": [
            {"name": "crm", "type": "postgresql", "settings": {},
             "write": {"tables": ["public.events", "public.scores"], "upsert": ["public.scores"]}},
            {"name": "ro", "type": "postgresql", "settings": {}},
            {"name": "lake", "type": "s3", "settings": {"bucket": "data"}, "write": {"prefix": "exports/"}},
            {"name": "lake_ro", "type": "s3", "settings": {"bucket": "data"}},
            {"name": "denied", "type": "s3", "settings": {"bucket": "data"},
             "write": {"refused": "you have read access to this space: writing needs write"}},
            {"name": "api", "type": "http", "settings": {}},
        ],
    }
    cfg.update(extra)
    return cfg


class _Reader:
    """Stands in for a DoPut's reader: a table's batches, as Flight chunks."""

    class _Chunk:
        def __init__(self, data):
            self.data = data

    def __init__(self, table, chunk=2):
        self.schema = table.schema
        self.batches = table.to_batches(max_chunksize=chunk)

    def __iter__(self):
        return (self._Chunk(b) for b in self.batches)


class _WritesCase(unittest.TestCase):
    """A Writes over the in-memory stand-in, and its records."""

    def setUp(self):
        import os
        import tempfile
        from unittest import mock

        self.tmp = tempfile.mkdtemp(dir="/tmp")
        # Object storage has no folders; a local one stands in, made first.
        os.makedirs(os.path.join(self.tmp, "exports", "2026"))
        self.con = writable(self.tmp)
        roots = mock.patch.object(fetcher, "object_root", lambda typ, s: self.tmp + "/")
        roots.start()
        self.addCleanup(roots.stop)
        self.writes = fetcher.Writes(write_cfg(), self.con)

    def put(self, writes=None, data=None, **cmd):
        import io
        from contextlib import redirect_stderr

        import pyarrow as pa

        data = data if data is not None else pa.table({"id": [1, 2, 3], "score": [0.1, 0.2, 0.3]})
        err = io.StringIO()
        with redirect_stderr(err):
            try:
                return (writes or self.writes).put(json.dumps(cmd).encode(), _Reader(data)), err.getvalue()
            finally:
                self.last_record = err.getvalue()

    def refused(self, why, **cmd):
        with self.assertRaisesRegex(fetcher.Refused, why, msg=cmd):
            self.put(**cmd)
        rec = self.records(self.last_record)
        self.assertEqual(rec[-1]["outcome"], "refused", self.last_record)
        return rec[-1]

    def records(self, text):
        import hashlib
        import hmac as _hmac

        out = []
        for line in text.splitlines():
            if not line.startswith(fetcher.RECORD):
                continue
            mac, payload = line[len(fetcher.RECORD):].split(" ", 1)
            want = _hmac.new(bytes.fromhex(WRITE_KEY), payload.encode(), hashlib.sha256).hexdigest()
            self.assertEqual(mac, want, "the record's signature")
            out.append(json.loads(payload))
        return out

    def rows(self, table="crm.public.scores"):
        return self.con.cursor().execute(f"SELECT id FROM {table} ORDER BY id").fetchall()



class WritesTest(_WritesCase):
    """A run's writes: each refusal, all or nothing, the formats, the cap,
    the record nbsandboxd reads."""

    def test_append(self):
        done, err = self.put(op="append", name="crm", table="public.scores")
        self.assertEqual(done["rows"], 3)
        self.assertEqual(done["target"], "public.scores")
        self.assertGreater(done["bytes"], 0)
        self.assertEqual(self.rows(), [(0,), (1,), (2,), (3,)])
        # A missing column is left to its default.
        self.assertEqual(self.con.cursor().execute("SELECT note FROM crm.public.scores WHERE id = 3").fetchone(), ("none",))
        rec = self.records(err)
        self.assertEqual(done, {"rows": 3, "inserted": 3, "updated": 0, "skipped": 0, "bytes": done["bytes"],
                                "target": "public.scores"})
        rec = self.records(err)
        self.assertEqual(rec, [{"op": "append", "name": "crm", "type": "postgresql", "target": "public.scores",
                                "rows": 3, "bytes": done["bytes"], "outcome": "ok", "inserted": 3, "updated": 0,
                                "skipped": 0}])

    def test_append_all_or_nothing(self):
        import pyarrow as pa

        # The fourth row breaks the table's NOT NULL, in the second batch.
        bad = pa.table({"id": pa.array([10, 11, 12, None], pa.int32()), "score": [1.0, 2.0, 3.0, 4.0]})
        with self.assertRaises(Exception):
            self.put(op="append", name="crm", table="public.scores", data=bad)
        self.assertEqual(self.rows(), [(0,)], "nothing committed")
        self.assertEqual(self.records(self.last_record)[-1]["outcome"], "failed")
        # The connection still works afterwards.
        self.put(op="append", name="crm", table="public.scores")
        self.assertEqual(len(self.rows()), 4)

    def test_append_refusals(self):
        import pyarrow as pa

        self.refused("ro is read-only", op="append", name="ro", table="public.scores")
        self.refused("isn't one of the tables", op="append", name="crm", table="public.payroll")
        self.refused("isn't one of the tables", op="append", name="crm", table="PUBLIC.SCORES")
        self.refused("isn't one of the tables", op="append", name="crm", table='public.scores"; DROP TABLE x; --')
        self.refused("isn't one of the tables", op="append", name="crm", table="scores")
        self.refused("must be a name", op="append", name="crm")
        self.refused("no connection named 'other'", op="append", name="other", table="public.scores")
        self.refused("is a s3 connection", op="append", name="lake", table="public.scores")
        self.refused("is a http connection", op="append", name="api", table="public.scores")
        rec = self.refused("no column extra", op="append", name="crm", table="public.scores",
                           data=pa.table({"id": [1], "extra": ["x"]}))
        self.assertEqual(rec["target"], "public.scores")
        self.refused("no columns", op="append", name="crm", table="public.scores", data=pa.table({}))
        self.assertEqual(self.rows(), [(0,)], "nothing written")
        self.assertEqual(self.con.cursor().execute("SELECT count(*) FROM crm.public.payroll").fetchone(), (0,))

    def test_write_files(self):
        import os

        import pyarrow.csv as pacsv
        import pyarrow.parquet as pq

        done, err = self.put(op="write_file", name="lake", path="exports/daily.parquet")
        self.assertEqual(done["target"], "exports/daily.parquet")
        self.assertEqual(pq.read_table(os.path.join(self.tmp, "exports/daily.parquet")).column("id").to_pylist(), [1, 2, 3])
        done, _ = self.put(op="write_file", name="lake", path="exports/2026/daily.csv")
        t = pacsv.read_csv(os.path.join(self.tmp, "exports/2026/daily.csv"))
        self.assertEqual(t.column_names, ["id", "score"])
        self.assertEqual(t.num_rows, 3)
        self.assertEqual(self.records(err)[0]["type"], "s3")
        self.assertEqual(set(done), {"rows", "bytes", "target"}, "a file has no rows inserted or updated")

    def test_write_file_key_names_one_object(self):
        import os

        for _ in range(2):  # a retry with the same key writes the same object
            done, _ = self.put(op="write_file", name="lake", path="exports/daily.parquet", key="2026-12-16")
        self.assertEqual(done["target"], "exports/daily-2026-12-16.parquet")
        self.assertEqual(sorted(os.listdir(os.path.join(self.tmp, "exports"))), ["2026", "daily-2026-12-16.parquet"])

    def test_write_file_refusals(self):
        import os

        self.refused("lake_ro is read-only", op="write_file", name="lake_ro", path="exports/x.parquet")
        self.refused("denied: you have read access", op="write_file", name="denied", path="exports/x.parquet")
        self.refused("outside this connection's write prefix", op="write_file", name="lake", path="private/x.parquet")
        self.refused("outside this connection's write prefix", op="write_file", name="lake", path="exportsx/x.parquet")
        self.refused("outside this connection's write prefix", op="write_file", name="lake", path="/exports/x.parquet")
        self.refused(r"'\.\.'", op="write_file", name="lake", path="exports/../private/x.parquet")
        self.refused(r"'\.\.'", op="write_file", name="lake", path="exports/..")
        self.refused(r"'\.\.'", op="write_file", name="lake", path="exports\\..\\x.parquet")
        for path in ["exports//x.parquet", "exports/./x.parquet", "exports/.hidden.parquet", "exports/x y.parquet",
                     "exports/*.parquet", "exports/x.parquet?versionId=1", "exports/x'.parquet", "exports/\nx.parquet"]:
            self.refused("isn't a path the fetcher writes to", op="write_file", name="lake", path=path)
        for path in ["exports/x.json", "exports/x", "exports/x.PARQUET"]:
            self.refused("must end in .parquet or .csv", op="write_file", name="lake", path=path)
        self.refused("must be a file's path", op="write_file", name="lake")
        self.refused("key must be", op="write_file", name="lake", path="exports/x.parquet", key="../../x")
        self.refused("key must be", op="write_file", name="lake", path="exports/x.parquet", key="a/b")
        self.refused("is a postgresql connection", op="write_file", name="crm", path="exports/x.parquet")
        self.refused("is a http connection", op="write_file", name="api", path="exports/x.parquet")
        self.assertEqual(os.listdir(os.path.join(self.tmp, "exports")), ["2026"], "nothing written")

    def test_bad_commands(self):
        import io
        from contextlib import redirect_stderr

        import pyarrow as pa

        for raw in [b"not json", b"[]", b'{"op": "delete", "name": "crm"}', b'{"op": "append"}', b"x" * 5000]:
            with redirect_stderr(io.StringIO()), self.assertRaises(fetcher.Refused, msg=raw):
                self.writes.put(raw, _Reader(pa.table({"id": [1]})))

    def test_cap(self):
        import os

        import pyarrow as pa

        writes = fetcher.Writes(write_cfg(max_bytes=200), self.con)
        small = pa.table({"id": pa.array([1], pa.int32())})
        self.put(writes, op="append", name="crm", table="public.scores", data=small)
        big = pa.table({"id": pa.array(range(100, 200), pa.int32())})
        with self.assertRaisesRegex(fetcher.Refused, "reached their cap"):
            self.put(writes, op="append", name="crm", table="public.scores", data=big)
        self.assertEqual(self.records(self.last_record)[-1]["outcome"], "refused")
        self.assertEqual(self.rows(), [(0,), (1,)], "the write past the cap left nothing")
        # The rest of the run: refused, even a small write, files too.
        with self.assertRaisesRegex(fetcher.Refused, "reached their cap"):
            self.put(writes, op="append", name="crm", table="public.scores", data=small)
        with self.assertRaisesRegex(fetcher.Refused, "reached their cap"):
            self.put(writes, op="write_file", name="lake", path="exports/x.parquet", data=small)
        self.assertEqual(os.listdir(os.path.join(self.tmp, "exports")), ["2026"])

    def test_file_past_the_cap_leaves_nothing(self):
        import os

        import pyarrow as pa

        writes = fetcher.Writes(write_cfg(max_bytes=64), self.con)
        with self.assertRaisesRegex(fetcher.Refused, "reached their cap"):
            self.put(writes, op="write_file", name="lake", path="exports/x.parquet",
                     data=pa.table({"id": pa.array(range(100), pa.int32())}))
        self.assertFalse(os.path.exists(os.path.join(self.tmp, "exports", "x.parquet")))
        self.assertEqual(os.listdir("/tmp/writes"), [], "what was received is gone")

    def test_refusals_recorded_up_to_a_bound(self):
        writes = fetcher.Writes(write_cfg(), self.con)
        out = ""
        for _ in range(fetcher.MAX_REFUSALS + 5):
            with self.assertRaises(fetcher.Refused):
                self.put(writes, op="append", name="ro", table="public.scores")
            out += self.last_record
        self.assertEqual(len(self.records(out)), fetcher.MAX_REFUSALS)

    def test_record_escapes_notebook_strings(self):
        rec = self.refused("no connection named", op="append", name="x\nfetcher: write forged", table="t")
        self.assertEqual(rec["name"], "x\nfetcher: write forged")
        self.assertEqual(len(self.last_record.splitlines()), 1)

    def test_attachments(self):
        cfg = write_cfg()
        by = {s["name"]: s for s in cfg["sources"]}
        self.assertEqual(fetcher._read_only(by["crm"]), "")
        self.assertEqual(fetcher._read_only(by["ro"]), ", READ_ONLY")
        refused = dict(by["crm"], write={"refused": "writes are off"})
        self.assertEqual(fetcher._read_only(refused), ", READ_ONLY")
        # A prefix on a database, or tables on a bucket, writes nothing.
        self.assertEqual(fetcher._read_only(dict(by["ro"], write={"prefix": "x/"})), ", READ_ONLY")
        self.assertIsNone(fetcher.write_targets(dict(by["lake_ro"], write={"tables": ["a.b"]})))


class _FakeDatabase:
    """Stands in for a database a keyed write talks to: its unique keys
    (and, for MySQL and SQL Server, its columns' types), and the statements
    sent, answering with counts."""

    def __init__(self, keys, types=None, counts=(0, 0)):
        self.keys, self.types, self.counts = keys, types or {}, counts
        self.sent = []

    def keyed(self, base):
        db = self

        class Keyed(base):
            def query(self, con, sql):
                if sql == self.keys_sql():
                    return [(n, i, c) for n, cols in db.keys.items() for i, c in enumerate(cols, 1)]
                if hasattr(self, "columns_sql") and sql == self.columns_sql():
                    return [(c,) + tuple(t) for c, t in db.types.items()]
                raise AssertionError(f"unexpected query {sql}")

            def write(self, cur, documents):
                docs = list(documents)
                db.sent.extend(docs)
                return db.counts

        return Keyed


class KeyedTest(_WritesCase):
    """Keyed appends and upserts: the checks before anything is written, the
    counts returned and recorded. The statements themselves run against
    real databases end to end (make test-connections)."""

    def database(self, keys, counts=(0, 0), typ="postgresql", types=None):
        from unittest import mock

        db = _FakeDatabase(keys, types, counts)
        p = mock.patch.dict(fetcher.KEYED, {typ: db.keyed(fetcher.KEYED[typ])})
        p.start()
        self.addCleanup(p.stop)
        return db

    def test_keyed_append(self):
        import pyarrow as pa

        db = self.database({"scores_pkey": ["id"]}, counts=(1, 0))
        done, err = self.put(op="append", name="crm", table="public.scores", key=["id"],
                             data=pa.table({"id": [2, 3, 1], "score": [0.2, 0.3, 0.1]}))
        self.assertEqual(done, {"rows": 3, "inserted": 1, "updated": 0, "skipped": 2, "bytes": done["bytes"],
                                "target": "public.scores"})
        self.assertEqual([json.loads(d) for d in db.sent],
                         [[{"id": 1, "score": 0.1}, {"id": 2, "score": 0.2}, {"id": 3, "score": 0.3}]])
        rec = self.records(err)[-1]
        self.assertEqual({k: rec[k] for k in ("op", "key", "rows", "inserted", "updated", "skipped", "outcome")},
                         {"op": "append", "key": ["id"], "rows": 3, "inserted": 1, "updated": 0, "skipped": 2,
                          "outcome": "ok"})
        self.assertEqual(self.rows(), [(0,)], "the in-memory table wasn't written: the database's statement was")

    def test_upsert(self):
        db = self.database({"scores_pkey": ["id"]}, counts=(1, 2))
        done, err = self.put(op="upsert", name="crm", table="public.scores", key="id")
        self.assertEqual((done["inserted"], done["updated"], done["skipped"]), (1, 2, 0))
        self.assertEqual(self.records(err)[-1]["op"], "upsert")
        self.assertEqual(len(db.sent), 1)

    def test_keyed_statements_split(self):
        import pyarrow as pa
        from unittest import mock

        db = self.database({"pk": ["id"]})
        with mock.patch.object(fetcher, "KEYED_STATEMENT_BYTES", 16):
            self.put(op="append", name="crm", table="public.scores", key=["id"],
                     data=pa.table({"id": list(range(5)), "score": [0.5] * 5}))
        self.assertEqual([len(json.loads(d)) for d in db.sent], [1, 1, 1, 1, 1])

    def test_keyed_refusals(self):
        import pyarrow as pa

        db = self.database({"scores_pkey": ["id"], "scores_note_key": ["note"], "scores_pair": ["id", "score"]})
        self.refused("upsert needs a key", op="upsert", name="crm", table="public.scores")
        rec = self.refused(r"public.events isn't one of the tables this connection may upsert into \(upsert_tables: "
                           r"public.scores\)", op="upsert", name="crm", table="public.events", key="id")
        self.assertEqual(rec["key"], ["id"])
        self.refused("isn't one of the tables", op="upsert", name="crm", table="public.payroll", key="id")
        self.refused("ro is read-only", op="upsert", name="ro", table="public.scores", key="id")
        self.refused("upsert writes rows into a database's table", op="upsert", name="lake", table="public.scores", key="id")
        rec = self.refused(r"no primary key or unique constraint on exactly \(score\).*its unique keys: scores_note_key "
                           r"\(note\); scores_pair \(id, score\); scores_pkey \(id\)",
                           op="append", name="crm", table="public.scores", key=["score"])
        self.assertEqual(rec["key"], ["score"])
        self.refused("no primary key", op="append", name="crm", table="public.scores", key=["id", "note"],
                     data=pa.table({"id": [1], "note": ["a"]}))
        self.refused("the key's column nope isn't in the data", op="append", name="crm", table="public.scores", key=["nope"])
        self.refused("the key's columns a, b aren't in the data", op="append", name="crm", table="public.scores", key=["a", "b"])
        self.refused("key must be a column's name", op="append", name="crm", table="public.scores", key=[])
        self.refused("key must be a column's name", op="append", name="crm", table="public.scores", key=[1])
        self.refused("key must be a column's name", op="append", name="crm", table="public.scores", key={"id": 1})
        self.refused("key must be a column's name", op="append", name="crm", table="public.scores", key=["id"] * 33)
        self.refused("key names a column twice", op="append", name="crm", table="public.scores", key=["id", "id"])
        self.refused("1 row has a null in the key", op="append", name="crm", table="public.scores", key="id",
                     data=pa.table({"id": [1, None], "score": [0.1, 0.2]}))
        self.refused("2 rows have a null in the key", op="upsert", name="crm", table="public.scores", key=["id", "score"],
                     data=pa.table({"id": [1, None, 3], "score": [0.1, 0.2, None]}))
        self.refused(r"the data has the key \(id=2\) 3 times", op="upsert", name="crm", table="public.scores", key="id",
                     data=pa.table({"id": [1, 2, 2, 2], "score": [0.1, 0.2, 0.3, 0.4]}))
        self.refused("binary column data", op="append", name="crm", table="public.events", key="id",
                     data=pa.table({"id": [1], "data": pa.array([b"x"], pa.binary())}))
        self.assertEqual(db.sent, [], "nothing was sent")
        self.assertEqual(self.rows(), [(0,)])

    def test_binary_columns_append_without_a_key(self):
        import pyarrow as pa

        done, _ = self.put(op="append", name="crm", table="public.events",
                           data=pa.table({"id": [1], "data": pa.array([b"x"], pa.binary())}))
        self.assertEqual(done["rows"], 1)

    def test_a_failure_rolls_back_and_hides_the_statement(self):
        import duckdb

        class Failing(fetcher.KEYED["postgresql"]):
            def unique_keys(self, con):
                return {"pk": ["id"]}

            def write(self, cur, documents):
                list(documents)
                raise duckdb.Error('Failed to execute query "BEGIN;\nWITH ... $nbs$[{"id":1,"secret":"x"}]$nbs$": '
                                   'ERROR:  duplicate key value violates unique constraint "scores_note_key"\nDETAIL: ...')

        from unittest import mock

        with mock.patch.dict(fetcher.KEYED, {"postgresql": Failing}):
            with self.assertRaisesRegex(duckdb.Error, r'^the database refused the write: duplicate key value violates '
                                                      r'unique constraint "scores_note_key"$'):
                self.put(op="append", name="crm", table="public.scores", key="id")
        rec = self.records(self.last_record)[-1]
        self.assertEqual(rec["outcome"], "failed")
        self.assertNotIn("secret", rec["reason"])

    def test_source_errors(self):
        cases = {
            'Failed to execute query "INSERT ... $t$[{"a":1}]$t$": ERROR:  invalid input syntax for type date: "x"\n':
                'invalid input syntax for type date: "x"',
            'IO Error: Failed to execute MySQL query "INSERT INTO `crm`.`t` ...": Incorrect date value: \'x\' for column \'d\' at row 1':
                "Incorrect date value: 'x' for column 'd' at row 1",
            "Invalid Input Error: SQL Server error [2627, severity 14]: Violation of PRIMARY KEY constraint.\n\nLINE 1: SELECT":
                "SQL Server error [2627, severity 14]: Violation of PRIMARY KEY constraint.",
        }
        for raw, want in cases.items():
            self.assertEqual(str(fetcher.source_error(Exception(raw))), "the database refused the write: " + want)


class KeyedStatementsTest(unittest.TestCase):
    """Each database's statement for a keyed append and an upsert: the
    names quoted, the data in one place."""

    COLS = ["id", 'we"ird`na]me', "score"]

    def make(self, typ, key=("id",), update=False, schema="public"):
        k = fetcher.KEYED[typ]("crm", schema, "scores", self.COLS, list(key), update)
        k.types = {"id": "bigint", 'we"ird`na]me': "varchar(10)", "score": "double"}
        return k

    def test_postgresql(self):
        k = self.make("postgresql")
        sql = k.statement('[{"id": 1}]')
        self.assertIn('INSERT INTO "public"."scores" ("id", "we""ird`na]me", "score") SELECT "id", "we""ird`na]me", "score" '
                      'FROM json_populate_recordset(NULL::"public"."scores", $nbs_', sql)
        self.assertIn('ON CONFLICT ("id") DO NOTHING RETURNING (xmax = 0) AS inserted', sql)
        up = self.make("postgresql", update=True).statement("[]")
        self.assertIn('ON CONFLICT ("id") DO UPDATE SET "we""ird`na]me" = EXCLUDED."we""ird`na]me", "score" = EXCLUDED."score"', up)
        # The data can't end the quoting: a tag it doesn't contain.
        doc = json.dumps([{"id": 1, "x": "$nbs_" + "0" * 16 + "$; DROP TABLE x"}])
        sql = k.statement(doc)
        tag = sql.split("NULL::\"public\".\"scores\", ")[1].split("[")[0]
        self.assertNotIn(tag, doc)
        self.assertEqual(sql.count(tag), 2)
        # Every column the key: an upsert has nothing to update.
        self.assertIn("DO NOTHING", fetcher.KEYED["postgresql"]("crm", "public", "t", ["id"], ["id"], True).statement("[]"))
        self.assertIn("to_regclass('\"public\".\"scores\"')", k.keys_sql())

    def test_mysql(self):
        k = self.make("mysql", schema="crm")
        sql = k.statement()
        self.assertEqual(sql, "INSERT INTO `crm`.`scores` (`id`, `we\"ird``na]me`, `score`) SELECT `id`, `we\"ird``na]me`, `score` "
                              "FROM JSON_TABLE(?, '$[*]' COLUMNS (`id` bigint PATH '$[0]' ERROR ON ERROR, "
                              "`we\"ird``na]me` varchar(10) PATH '$[1]' ERROR ON ERROR, `score` double PATH '$[2]' ERROR ON ERROR)) "
                              "AS nbs_s ON DUPLICATE KEY UPDATE `id` = `crm`.`scores`.`id`")
        up = self.make("mysql", update=True, schema="crm").statement()
        self.assertTrue(up.endswith("ON DUPLICATE KEY UPDATE `we\"ird``na]me` = nbs_s.`we\"ird``na]me`, `score` = nbs_s.`score`"), up)
        self.assertNotIn("IGNORE", sql)

    def test_mysql_other_unique_keys(self):
        def check(keys, columns, key, auto=()):
            k = fetcher.KEYED["mysql"]("crm", "crm", "scores", columns, key, False)
            db = _FakeDatabase(keys, {c: ("int", c in auto) for c in ["n", "id", "code", "score"]})
            k.__class__ = db.keyed(fetcher.KEYED["mysql"])
            k.check_table(None)

        check({"PRIMARY": ["id"]}, ["id", "score"], ["id"])
        # A key the data leaves a column out of that is AUTO_INCREMENT or
        # defaults to NULL can't collide.
        check({"PRIMARY": ["n"], "code": ["code"]}, ["code", "score"], ["code"], auto=["n"])
        with self.assertRaisesRegex(fetcher.Refused, r"another unique key, PRIMARY \(n\).*ON DUPLICATE KEY UPDATE acts on whichever"):
            check({"PRIMARY": ["n"], "code": ["code"]}, ["n", "code", "score"], ["code"], auto=["n"])
        check({"PRIMARY": ["id"], "code": ["code"]}, ["id", "score"], ["id"], auto=["code"])
        with self.assertRaisesRegex(fetcher.Refused, r"another unique key, code \(code\)"):
            check({"PRIMARY": ["id"], "code": ["code"]}, ["id", "code", "score"], ["id"], auto=["code"])
        with self.assertRaisesRegex(fetcher.Refused, r"another unique key, code \(code\)"):
            check({"PRIMARY": ["id"], "code": ["code"]}, ["id", "score"], ["id"])  # NOT NULL, or a default
        with self.assertRaisesRegex(fetcher.Refused, r"no primary key or unique constraint on exactly \(code\)"):
            check({"PRIMARY": ["id"], "code": ["code(4)"]}, ["id", "code"], ["code"])

    def test_sqlserver(self):
        k = self.make("sqlserver", schema="dbo")
        k.types = {"id": "bigint", 'we"ird`na]me': "nvarchar(10)", "score": "float"}
        sql = k.statement("[[1, \"it's\", 2.5]]")
        self.assertIn("MERGE [dbo].[scores] WITH (HOLDLOCK) AS nbs_t USING (SELECT [id], [we\"ird`na]]me], [score] "
                      "FROM OPENJSON(N'[[1, \"it''s\", 2.5]]') WITH ([id] bigint '$[0]', [we\"ird`na]]me] nvarchar(10) '$[1]', "
                      "[score] float '$[2]')) AS nbs_s ON nbs_t.[id] = nbs_s.[id] WHEN NOT MATCHED BY TARGET THEN INSERT", sql)
        self.assertNotIn("WHEN MATCHED", sql)
        self.assertIn("OUTPUT $action INTO @nbs_actions", sql)
        up = self.make("sqlserver", key=("id", "score"), update=True, schema="dbo")
        up.types = k.types
        sql = up.statement("[]")
        self.assertIn("ON nbs_t.[id] = nbs_s.[id] AND nbs_t.[score] = nbs_s.[score] "
                      "WHEN MATCHED THEN UPDATE SET [we\"ird`na]]me] = nbs_s.[we\"ird`na]]me] WHEN NOT MATCHED", sql)
        self.assertIn("OBJECT_ID(N'[dbo].[scores]')", k.keys_sql())

    def test_sqlserver_types(self):
        t = fetcher.mssql_type
        self.assertEqual(t("nvarchar", -1, None, None, None), "nvarchar(max)")
        self.assertEqual(t("varchar", 10, None, None, None), "varchar(10)")
        self.assertEqual(t("decimal", None, 10, 2, None), "decimal(10, 2)")
        self.assertEqual(t("datetime2", None, None, None, 3), "datetime2(3)")
        self.assertEqual(t("ntext", 1073741823, None, None, None), "nvarchar(max)")
        self.assertEqual(t("int", None, 10, 0, None), "int")

    def test_documents(self):
        import datetime

        import duckdb
        import pyarrow as pa

        tz = datetime.timezone(datetime.timedelta(hours=7))
        data = pa.table({"id": [1, 2, 3], "at": [datetime.datetime(2026, 12, 16, 10, tzinfo=tz)] * 3,
                         "note": ["a", None, 'q"uote']})
        cur = duckdb.connect()
        pg = fetcher.KEYED["postgresql"]("crm", "public", "t", data.column_names, ["id"], False)
        pg.check_types(data.schema)
        docs = [json.loads(d) for d in pg.documents(cur, data, 2)]
        self.assertEqual([[r["id"] for r in d] for d in docs], [[1, 2], [3]])
        self.assertEqual(docs[0][1]["note"], None)
        self.assertTrue(docs[0][0]["at"].endswith("+00"), docs[0][0]["at"])  # an instant: PostgreSQL reads the offset
        ms = fetcher.KEYED["sqlserver"]("crm", "dbo", "t", data.column_names, ["id"], False)
        ms.check_types(data.schema)
        docs = [json.loads(d) for d in ms.documents(cur, data, 5)]
        self.assertEqual(docs, [[[1, "2026-12-16 03:00:00", "a"], [2, "2026-12-16 03:00:00", None],
                                 [3, "2026-12-16 03:00:00", 'q"uote']]])


class WritableGateTest(unittest.TestCase):
    """sql() on a run with a writable attachment: still one SELECT."""

    @classmethod
    def setUpClass(cls):
        import tempfile

        cls.tmp = tempfile.mkdtemp(dir="/tmp")
        cls.server = fetcher.Fetcher("grpc://127.0.0.1:0", CFG)
        cls.server.base = writable(cls.tmp)
        cls.server.writes = fetcher.Writes(write_cfg(), cls.server.base)
        threading.Thread(target=cls.server.serve, daemon=True).start()
        cls.loc = f"grpc://127.0.0.1:{cls.server.port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()

    def client(self, token="fetcher-token"):
        return fl.FlightClient(self.loc), fl.FlightCallOptions(headers=[(b"authorization", f"Bearer {token}".encode())])

    def test_sql_cant_write(self):
        import os

        c, o = self.client()
        for q in ["INSERT INTO crm.public.scores VALUES (9, 9, 'x')",
                  "INSERT INTO crm.public.scores SELECT 9, 9, 'x'",
                  "UPDATE crm.public.scores SET score = 1",
                  "DELETE FROM crm.public.scores",
                  "DROP TABLE crm.public.scores",
                  "CREATE TABLE crm.public.x AS SELECT 1",
                  f"COPY crm.public.scores TO '{self.tmp}/x.csv'",
                  f"COPY (SELECT 1) TO '{self.tmp}/x.csv'",
                  "SELECT * FROM postgres_execute('crm', 'INSERT INTO scores VALUES (9)')",
                  "SELECT * FROM postgres_query('crm', 'INSERT INTO scores VALUES (9) RETURNING id')",
                  "SELECT * FROM query('INSERT INTO crm.public.scores VALUES (9, 9, ''x'')')",
                  "WITH x AS (INSERT INTO crm.public.scores VALUES (9, 9, 'x') RETURNING id) SELECT * FROM x",
                  "SELECT 1; INSERT INTO crm.public.scores VALUES (9, 9, 'x')"]:
            with self.assertRaisesRegex(fl.FlightError, "refused", msg=q):
                c.do_get(fl.Ticket(q.encode()), o).read_all()
        t = c.do_get(fl.Ticket(b"SELECT count(*) AS n FROM crm.public.scores WHERE id = 9"), o).read_all()
        self.assertEqual(t.column("n").to_pylist(), [0])
        with self.assertRaisesRegex(fl.FlightError, "does not exist"):  # never created
            c.do_get(fl.Ticket(b"SELECT count(*) AS n FROM crm.public.x"), o).read_all()
        self.assertEqual(os.listdir(self.tmp), [])

    def test_do_put(self):
        import pyarrow as pa

        c, o = self.client()
        data = pa.table({"id": pa.array([7, 8], pa.int32())})
        cmd = json.dumps({"op": "append", "name": "crm", "table": "public.scores"}).encode()
        w, meta = c.do_put(fl.FlightDescriptor.for_command(cmd), data.schema, o)
        w.write_table(data)
        w.done_writing()
        done = json.loads(meta.read().to_pybytes())
        w.close()
        self.assertEqual(done["rows"], 2)
        self.assertEqual(done["target"], "public.scores")
        # Refused: the reason reaches the notebook.
        cmd = json.dumps({"op": "append", "name": "crm", "table": "public.payroll"}).encode()
        with self.assertRaisesRegex(fl.FlightError, "refused: public.payroll isn't one of the tables"):
            w, meta = c.do_put(fl.FlightDescriptor.for_command(cmd), data.schema, o)
            w.write_table(data)
            w.done_writing()
            meta.read()
            w.close()
        # A path descriptor isn't a write.
        with self.assertRaisesRegex(fl.FlightError, "refused: a write's descriptor is a command"):
            w, meta = c.do_put(fl.FlightDescriptor.for_path("crm"), data.schema, o)
            w.write_table(data)
            w.close()
        # Without the run's token, nothing.
        c, o = self.client("wrong")
        with self.assertRaises(fl.FlightUnauthenticatedError):
            w, _ = c.do_put(fl.FlightDescriptor.for_command(cmd), data.schema, o)
            w.write_table(data)
            w.close()


class StartErrorTest(unittest.TestCase):
    """A source that can't be attached: one line naming it and where it
    points, without the forwarder's local address."""

    def test_names_the_source(self):
        cfg = dict(CFG, sources=[{"name": "crm", "type": "postgresql", "secret": "pw",
                                  "settings": {"host": "pg.invalid", "port": 5432, "database": "crm", "user": "reader", "tls": "off"}}])
        with self.assertRaises(Exception) as ctx:
            fetcher.connect(cfg)
        msg = fetcher.start_error(ctx.exception)
        self.assertTrue(msg.startswith("crm (postgresql, pg.invalid:5432): "), msg)
        self.assertNotIn("127.0.0.1", msg)
        self.assertNotIn("hostaddr", msg)
        self.assertNotIn("\n", msg)

    def test_the_gateways_reason_wins(self):
        # The driver sees only its connection close; the gateway said why.
        fetcher._attaching.update(name="crm", type="postgresql", target="pg.invalid:5432")
        fetcher._refused["pg.invalid:5432"] = "the gateway refused pg.invalid:5432 (502 Bad Gateway): lookup pg.invalid: no such host"
        try:
            msg = fetcher.start_error(Exception("IO Error: server closed the connection unexpectedly"))
        finally:
            fetcher._attaching.clear()
            fetcher._refused.clear()
        self.assertEqual(msg, "crm (postgresql, pg.invalid:5432): the gateway refused pg.invalid:5432 (502 Bad Gateway): lookup pg.invalid: no such host")


if __name__ == "__main__":
    unittest.main()
