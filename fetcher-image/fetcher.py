# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""nbsandbox fetcher: a run's reader of external data (docs/project/plan-data-access.md).

It holds the run's credentials, which the run never sees, and answers the
run's SQL over Arrow Flight: a DoGet ticket is one SELECT, and the result
streams back as Arrow record batches. Three layers keep a query to reading
what the run's space binds:

1. the gate: one SELECT statement, no pass-through functions (SQL sent to a
   source as is) and nothing that runs SQL from a string;
2. DuckDB itself, locked after set-up: no file or network access beyond the
   run's sources, no extensions loaded or installed, settings locked;
3. the source's own role, which the connection's owner grants: read-only.

Writes (docs/project/plan-writes.md) never go through SQL: a DoPut names
one target (a listed table, or a path under the connection's write prefix),
and the fetcher builds the INSERT or the COPY ... TO itself, with checked,
quoted names. Only a connection its owner made writable, in a run whose
caller may write, is attached without READ_ONLY.

Every source is reached through the egress gateway, with the run's token.
"""

import hashlib
import hmac
import json
import os
import re
import select
import socket
import sys
import threading

import duckdb
import pyarrow as pa
import pyarrow.flight as fl

import httpapi

EXTENSIONS = "/opt/nbsandbox-fetcher/extensions"
BATCH_ROWS = 65536

# Functions the gate refuses: they send SQL to a source as is, run SQL from
# a string, or tell what the fetcher holds.
REFUSED = {"query", "query_table", "getenv", "which_secret", "current_setting"}
REFUSED_PREFIXES = ("postgres_", "mysql_", "mssql_", "sqlite_", "odbc_", "duckdb_", "pragma_")
DOTDOT = re.compile(r"(^|/)\.\.(/|$)")


# The line nbsandboxd shows when the fetcher can't start (the Go backends
# match it).
START_FAILED = "fetcher: can't start: "


class Refused(Exception):
    """A query the gate refuses, or a write the fetcher refuses; the message
    says why."""


# For a start error's message: the source being attached, and each
# forwarder's local port and the endpoint it stands for.
_attaching = {}
_forwarded = {}
_refused = {}  # endpoint -> why the gateway refused it (its status and reason)


def start_error(e):
    """One line for nbsandboxd to show: which name failed, where it points,
    and the driver's reason, without the forwarders' local addresses (the
    user never gave those)."""
    msg = " ".join(str(e).split())
    target = _attaching.get("target", "")
    if target in _refused:
        # The driver only saw its connection close: the gateway's reason is
        # the one that helps.
        msg = _refused[target]
    msg = re.sub(r'Unable to connect to Postgres at "[^"]*": ', "", msg)
    for port, target in _forwarded.items():
        msg = re.sub(rf'connection to server at "127\.0\.0\.1", port {port} failed: ', "", msg)
        msg = msg.replace(f"127.0.0.1:{port}", target).replace(f"'127.0.0.1' ({port})", target)
    if _attaching:
        where = f"{_attaching['type']}, {_attaching['target']}" if _attaching.get("target") else _attaching["type"]
        msg = f"{_attaching['name']} ({where}): {msg}"
    return msg


def _walk(node, fn):
    if isinstance(node, dict):
        fn(node)
        for v in node.values():
            _walk(v, fn)
    elif isinstance(node, list):
        for v in node:
            _walk(v, fn)


def _strings(node):
    out = []

    def add(n):
        out.extend(v for v in n.values() if isinstance(v, str))

    _walk(node, add)
    return out


def gate(con, sql):
    """Refuses anything but one plain SELECT. con is a connection to parse with."""
    tree = json.loads(con.execute("SELECT json_serialize_sql(?)", [sql]).fetchone()[0])
    if tree.get("error"):
        msg = tree.get("error_message", "")
        if "Only SELECT" in msg:
            raise Refused("only SELECT queries are allowed")
        raise Refused(msg.splitlines()[0] if msg else "the query doesn't parse")
    if len(tree.get("statements", [])) != 1:
        raise Refused("one statement at a time")

    def check(n):
        name = n.get("function_name")
        if isinstance(name, str):
            low = name.lower()
            if low in REFUSED or low.startswith(REFUSED_PREFIXES):
                raise Refused(f"{name}() isn't allowed")
        if n.get("type") == "TABLE_FUNCTION":
            # A table function's arguments are written out, never computed:
            # 's3://b/.' || './x' or chr(46) || chr(46) would make a path
            # the '..' check below can't see.
            for arg in n.get("function", {}).get("children", []):
                if not _written_out(arg):
                    raise Refused("a table function's arguments must be written out as values, not computed")
            for s in _strings(n.get("function", {})):
                if DOTDOT.search(s):
                    raise Refused("paths may not contain '..'")
        if n.get("type") == "BASE_TABLE":
            # A path or URL in FROM (a "replacement scan") reads a file with
            # no function to check: files are read through a name's
            # functions, lake.parquet('path').
            t = str(n.get("table_name", ""))
            if "/" in t or ":" in t or "\\" in t:
                raise Refused("read files through a name's functions, e.g. lake.parquet('path'), not a path in FROM")

    _walk(tree, check)


# What a value written out in a table function's arguments may be: a
# constant, a cast of one, a list or struct of them, or name = value.
_WRITTEN = {"list_value", "struct_pack", "row", "array_value"}


def _written_out(e):
    cls = e.get("class")
    if cls == "CONSTANT":
        return True
    if cls == "CAST":
        return _written_out(e.get("child", {}))
    if cls == "COMPARISON" and e.get("type") == "COMPARE_EQUAL" and e.get("left", {}).get("class") == "COLUMN_REF":
        return _written_out(e.get("right", {}))
    if cls == "FUNCTION" and str(e.get("function_name", "")).lower() in _WRITTEN:
        return all(_written_out(c) for c in e.get("children", []))
    return False


def _lit(v):
    """A SQL string literal."""
    return "'" + str(v).replace("'", "''") + "'"


def _ident(v):
    """A SQL identifier (names are checked by nbsandboxd: [a-z][a-z0-9_-]*)."""
    return '"' + str(v).replace('"', '""') + '"'


class Vault:
    """Reads the run's secrets from Vault, as the fetchers' role: it logs in
    with its own service account token (Kubernetes auth), reaches Vault
    through the gateway like any source, and revokes its token when done."""

    def __init__(self, cfg, gw):
        import ssl
        import urllib.request

        self.cfg = cfg
        proxy = f"http://run:{gw['token']}@{gw['address']}"
        ctx = ssl.create_default_context(cadata=cfg["ca_pem"]) if cfg.get("ca_pem") else ssl.create_default_context()
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({"http": proxy, "https": proxy}), urllib.request.HTTPSHandler(context=ctx)
        )
        with open(cfg["token_file"]) as f:
            jwt = f.read().strip()
        auth = self._call("POST", f"/v1/auth/{cfg['auth_mount']}/login", {"role": cfg["role"], "jwt": jwt})
        self.token = auth["auth"]["client_token"]

    def _call(self, method, path, body=None):
        import urllib.error
        import urllib.request

        req = urllib.request.Request(
            self.cfg["address"].rstrip("/") + path, method=method,
            data=json.dumps(body).encode() if body is not None else None,
            headers={"Content-Type": "application/json"},
        )
        if getattr(self, "token", None):
            req.add_header("X-Vault-Token", self.token)
        try:
            with self.opener.open(req, timeout=15) as r:
                raw = r.read()
        except urllib.error.HTTPError as e:
            errs = json.loads(e.read() or b"{}").get("errors") or []
            raise OSError(f"vault {method} {path.split('?')[0]}: {e.code} {'; '.join(errs)}") from None
        return json.loads(raw) if raw else {}

    def read(self, path, key):
        data = self._call("GET", f"/v1/{self.cfg['mount']}/data/{path}")["data"]["data"]
        if key not in data:
            raise OSError(f"vault: no key {key!r} at {path}")
        return str(data[key])

    def close(self):
        try:
            self._call("POST", "/v1/auth/token/revoke-self")
        except OSError:
            pass


# A connection's tls, in each driver's words.
PG_SSLMODE = {"off": "disable", "prefer": "prefer", "require": "require", "verify": "verify-full"}
MYSQL_SSL_MODE = {"off": "DISABLED", "prefer": "PREFERRED", "require": "REQUIRED", "verify": "VERIFY_IDENTITY"}
SYSTEM_CAS = "/etc/ssl/certs/ca-certificates.crt"


def _ca_file(name, *pems):
    """Writes certificates to a file of the fetcher's own (a tmpfs)."""
    os.makedirs("/tmp/nbsandbox-ca", mode=0o700, exist_ok=True)
    path = f"/tmp/nbsandbox-ca/{name}"
    with open(path, "w") as f:
        f.write("\n".join(p.strip() + "\n" for p in pems))
    return path


class Forwarder:
    """A local TCP port tunnelled to host:port through the gateway (CONNECT).

    Database drivers speak their own protocol and know no HTTP proxy: they
    connect here, and each connection becomes a tunnel."""

    def __init__(self, gateway, token, target, listen=("127.0.0.1", 0)):
        self.gateway, self.token, self.target = gateway, token, target
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.sock.bind(listen)
        self.sock.listen(64)
        self.port = self.sock.getsockname()[1]
        _forwarded[self.port] = target
        threading.Thread(target=self._accept, daemon=True).start()

    def _accept(self):
        while True:
            try:
                c, _ = self.sock.accept()
            except OSError:
                return
            threading.Thread(target=self._serve, args=(c,), daemon=True).start()

    def _open(self):
        host, port = self.gateway.rsplit(":", 1)
        up = socket.create_connection((host, int(port)), timeout=10)
        up.sendall(
            f"CONNECT {self.target} HTTP/1.1\r\nHost: {self.target}\r\n"
            f"Proxy-Authorization: Bearer {self.token}\r\n\r\n".encode()
        )
        head = b""
        while b"\r\n\r\n" not in head:
            b = up.recv(4096)
            if not b:
                break
            head += b
            if len(head) > 16384:
                break
        status = head.split(b"\r\n", 1)[0].decode(errors="replace")
        if " 200 " not in status + " ":
            # The reason is the response's body: read what comes, briefly.
            body = head.split(b"\r\n\r\n", 1)[1] if b"\r\n\r\n" in head else b""
            up.settimeout(1)
            try:
                while len(body) < 2048:
                    b = up.recv(2048)
                    if not b:
                        break
                    body += b
            except OSError:
                pass
            up.close()
            why = " ".join(status.split(" ", 1)[1:]).strip()
            reason = " ".join(body[:2048].decode(errors="replace").split())
            _refused[self.target] = f"the gateway refused {self.target} ({why})" + (f": {reason}" if reason else "")
            raise OSError(_refused[self.target])
        up.settimeout(None)
        rest = head.split(b"\r\n\r\n", 1)[1]
        return up, rest

    def _serve(self, down):
        try:
            up, rest = self._open()
        except OSError as e:
            print(f"fetcher: {e}", file=sys.stderr)
            down.close()
            return
        if rest:
            down.sendall(rest)
        socks = [down, up]
        try:
            while True:
                r, _, _ = select.select(socks, [], [])
                for s in r:
                    b = s.recv(65536)
                    if not b:
                        return
                    (up if s is down else down).sendall(b)
        except OSError:
            pass
        finally:
            down.close()
            up.close()


def azure_endpoint(s):
    """An Azure Blob source's endpoint: its setting, or Azure's public one."""
    return (s.get("endpoint") or f"https://{s['account']}.blob.core.windows.net").rstrip("/")


def azure_connection_string(s, secret):
    """The connection string the azure extension is given: always built here,
    from the source's own settings and its credential, so it reaches the
    endpoint nbsandboxd allowed and no other. A connection string the owner
    stored is read for its key or SAS, and must agree with the settings."""
    account, endpoint = s["account"], azure_endpoint(s)
    auth = s.get("auth") or "connection_string"
    key = sas = ""
    if auth == "account_key":
        key = secret
    elif auth == "sas":
        sas = secret.lstrip("?")
    elif auth == "connection_string":
        parts = {}
        for p in secret.split(";"):
            k, eq, v = p.strip().partition("=")
            if eq:
                parts[k.lower()] = v.strip()
        if parts.get("accountname") and parts["accountname"] != account:
            raise ValueError(f"the connection string is for account {parts['accountname']!r}, not {account!r}")
        be = parts.get("blobendpoint", "").rstrip("/")
        if be and be != endpoint:
            raise ValueError(f"the connection string's BlobEndpoint is {be}: set the connection's endpoint to it")
        if not be and parts.get("endpointsuffix", "core.windows.net") != "core.windows.net" and not s.get("endpoint"):
            raise ValueError(f"the connection string is for {parts['endpointsuffix']}: set the connection's endpoint "
                             f"(https://{account}.blob.{parts['endpointsuffix']})")
        key, sas = parts.get("accountkey", ""), parts.get("sharedaccesssignature", "").lstrip("?")
        if not key and not sas:
            raise ValueError("the connection string has neither an AccountKey nor a SharedAccessSignature")
    if ";" in key or ";" in sas or "'" in key or "'" in sas:
        raise ValueError("the credential isn't an account key or SAS token (it holds ; or ')")
    if key:
        scheme = endpoint.split("://", 1)[0]
        return f"DefaultEndpointsProtocol={scheme};AccountName={account};AccountKey={key};BlobEndpoint={endpoint};"
    if sas:
        return f"BlobEndpoint={endpoint};SharedAccessSignature={sas};"
    return f"BlobEndpoint={endpoint};"  # auth none: a public container


DATABASES = ("postgresql", "mysql", "sqlserver")
OBJECT_STORES = ("s3", "azureblob")


def write_targets(src):
    """What this run may write through src: its listed tables (databases) or
    its write prefix (object storage); None if nothing (a read-only
    connection, or one this run may not write through: write.refused)."""
    w = src.get("write") or {}
    if w.get("refused"):
        return None
    if src.get("type") in DATABASES and w.get("tables"):
        return list(w["tables"])
    if src.get("type") in OBJECT_STORES and w.get("prefix"):
        return w["prefix"]
    return None


def _read_only(src):
    """A database's ATTACH option: read-only unless this run may append to
    some of its tables."""
    return "" if write_targets(src) else ", READ_ONLY"


def object_root(typ, s):
    """An object store's root, as DuckDB names it: its bucket or container."""
    if typ == "s3":
        return f"s3://{s['bucket']}/"
    if typ == "azureblob":
        return f"az://{s['container']}/"
    return ""


def connect(cfg):
    """A DuckDB connection with the run's sources attached, then locked."""
    # SQL Server's extension is a community one (signed with the community
    # key): allowed only when a source needs it, to load the copy installed
    # in the image. Once locked, nothing else can be installed or loaded.
    community = any(src.get("type") == "sqlserver" for src in cfg.get("sources", []))
    con = duckdb.connect(
        config={
            "extension_directory": EXTENSIONS,
            "autoinstall_known_extensions": "false",
            "autoload_known_extensions": "false",
            "allow_community_extensions": "true" if community else "false",
            "allow_unsigned_extensions": "false",
            "allow_persistent_secrets": "false",
        }
    )
    gw = dict(cfg["gateway"])
    # On Kubernetes the worker resolves the gateway (fetchers have no DNS).
    gw["address"] = os.environ.get("NBSANDBOX_FETCHER_GATEWAY") or gw["address"]
    allowed = []
    served = []
    apis = {}
    # The run's own credentials (credential per_run): in the environment
    # (Docker; dropped once read) or a file the fetcher rereads (Kubernetes).
    credentials = httpapi.Credentials(os.environ.pop("NBSANDBOX_FETCHER_CREDENTIALS_JSON", ""),
                                      os.environ.get("NBSANDBOX_FETCHER_CREDENTIALS", ""))
    loaded = set()
    s3_cas = []
    azure_cas = []
    # Secrets in Vault: read now, all at once, and the token revoked.
    from_vault = {}
    if cfg.get("vault"):
        vault = Vault(cfg["vault"], gw)
        try:
            for src in cfg.get("sources", []):
                if src.get("secret_vault"):
                    v = src["secret_vault"]
                    from_vault[src["name"]] = vault.read(v["path"], v["key"])
        finally:
            vault.close()
    for i, src in enumerate(cfg.get("sources", [])):
        name, typ, s = src["name"], src["type"], src.get("settings", {})
        _attaching.clear()
        target = f"{s['host']}:{s.get('port')}" if s.get("host") else s.get("endpoint") or s.get("url", "")
        if typ == "azureblob":
            target = azure_endpoint(s)
        _attaching.update(name=name, type=typ, target=target)
        secret = src.get("secret") or from_vault.get(name, "")
        if src.get("secret_file"):  # a mounted Secret (Kubernetes): nbsandboxd never read it
            with open(src["secret_file"]) as f:
                secret = f.read().strip()
        sec = f"nbs_{i}"
        tls = s.get("tls") or "prefer"
        if typ == "postgresql":
            if "postgres" not in loaded:
                con.execute("LOAD postgres")
                loaded.add("postgres")
            fwd = Forwarder(gw["address"], gw["token"], f"{s['host']}:{s['port']}")
            # libpq connects to hostaddr (the forwarder) and checks the
            # certificate against host, the source's own name.
            opts = f"hostaddr=127.0.0.1 sslmode={PG_SSLMODE[tls]}"
            if tls == "verify":
                opts += " sslrootcert=" + (_ca_file(f"{sec}.pem", s["ca"]) if s.get("ca") else "system")
            con.execute(
                f"CREATE SECRET {sec} (TYPE postgres, HOST {_lit(s['host'])}, PORT {fwd.port}, "
                f"DATABASE {_lit(s['database'])}, USER {_lit(s['user'])}, PASSWORD {_lit(secret)})"
            )
            con.execute(f"ATTACH {_lit(opts)} AS {_ident(name)} (TYPE postgres, SECRET {sec}{_read_only(src)})")
        elif typ == "mysql":
            if "mysql" not in loaded:
                con.execute("LOAD mysql")
                loaded.add("mysql")
            # With tls verify the source's name resolves to the forwarder
            # (src["listen"], a host alias), so the client checks that name:
            # it skips the check when it connects to 127.0.0.1.
            target = f"{s['host']}:{s['port']}"
            if src.get("listen"):
                fwd = Forwarder(gw["address"], gw["token"], target, (src["listen"], int(s["port"])))
                host = s["host"]
            else:
                fwd = Forwarder(gw["address"], gw["token"], target)
                host = "127.0.0.1"
            opts = f"SSL_MODE {_lit(MYSQL_SSL_MODE[tls])}"
            if tls == "verify":
                opts += ", SSL_CA " + _lit(_ca_file(f"{sec}.pem", s["ca"]) if s.get("ca") else SYSTEM_CAS)
            con.execute(
                f"CREATE SECRET {sec} (TYPE mysql, HOST {_lit(host)}, PORT {fwd.port}, "
                f"DATABASE {_lit(s['database'])}, USER {_lit(s['user'])}, PASSWORD {_lit(secret)}, {opts})"
            )
            con.execute(f"ATTACH '' AS {_ident(name)} (TYPE mysql, SECRET {sec}{_read_only(src)})")
        elif typ == "sqlserver":
            if "mssql" not in loaded:
                con.execute("LOAD mssql")
                loaded.add("mssql")
            fwd = Forwarder(gw["address"], gw["token"], f"{s['host']}:{s['port']}")
            # The extension (0.2.5) encrypts by default and checks no
            # certificate: nbsandboxd refuses tls verify for it.
            enc = {"off": ", USE_ENCRYPT false", "require": ", USE_ENCRYPT true"}.get(tls, "")
            con.execute(
                f"CREATE SECRET {sec} (TYPE mssql, HOST '127.0.0.1', PORT {fwd.port}, "
                f"DATABASE {_lit(s['database'])}, USER {_lit(s['user'])}, PASSWORD {_lit(secret)}{enc})"
            )
            con.execute(f"ATTACH '' AS {_ident(name)} (TYPE mssql, SECRET {sec}{_read_only(src)})")
        elif typ == "s3":
            if "httpfs" not in loaded:
                con.execute("LOAD httpfs")
                loaded.add("httpfs")
            root = f"s3://{s['bucket']}/"
            opts = [
                "TYPE s3",
                f"ENDPOINT {_lit(s['endpoint'])}",
                f"REGION {_lit(s.get('region') or 'us-east-1')}",
                f"URL_STYLE {_lit(s.get('url_style') or 'vhost')}",
                f"USE_SSL {'true' if s.get('use_ssl', True) else 'false'}",
                f"SCOPE {_lit(root)}",
            ]
            if s.get("access_key_id"):
                opts += [f"KEY_ID {_lit(s['access_key_id'])}", f"SECRET {_lit(secret)}"]
            if s.get("ca"):
                s3_cas.append(s["ca"])
            con.execute(f"CREATE SECRET {sec} ({', '.join(opts)})")
            schema = _ident(name)
            con.execute(f"CREATE SCHEMA {schema}")
            con.execute(f"CREATE MACRO {schema}.parquet(p) AS TABLE SELECT * FROM read_parquet({_lit(root)} || p)")
            con.execute(f"CREATE MACRO {schema}.csv(p) AS TABLE SELECT * FROM read_csv({_lit(root)} || p)")
            allowed.append(root)
        elif typ == "azureblob":
            if "azure" not in loaded:
                con.execute("LOAD azure")
                loaded.add("azure")
            root = f"az://{s['container']}/"
            if s.get("ca"):
                azure_cas.append(s["ca"])
            # The azure extension takes its proxy from the secret: its
            # azure_http_proxy settings are for credential chains only.
            con.execute(
                f"CREATE SECRET {sec} (TYPE azure, CONNECTION_STRING {_lit(azure_connection_string(s, secret))}, "
                f"SCOPE {_lit(root)}, HTTP_PROXY {_lit('http://' + gw['address'])}, "
                f"PROXY_USER_NAME 'run', PROXY_PASSWORD {_lit(gw['token'])})"
            )
            schema = _ident(name)
            con.execute(f"CREATE SCHEMA {schema}")
            con.execute(f"CREATE MACRO {schema}.parquet(p) AS TABLE SELECT * FROM read_parquet({_lit(root)} || p)")
            con.execute(f"CREATE MACRO {schema}.csv(p) AS TABLE SELECT * FROM read_csv({_lit(root)} || p)")
            allowed.append(root)
        elif typ == "http":
            # Called by the notebook's own code, through httpapi: not in SQL.
            ca = _ca_file(f"{sec}.pem", open(SYSTEM_CAS).read(), s["ca"]) if s.get("ca") else None
            own = None
            if src.get("credential"):  # the run's own (credential per_run), replaceable in a session
                own = lambda n=src["credential"]: credentials.get(n)
            apis[name] = httpapi.API(name, s, secret, gw["address"], gw["token"], ca, credential=own)
        else:
            continue  # a type this fetcher doesn't know
        served.append({"name": name, "type": typ, **({"write": True} if write_targets(src) else {})})
    _attaching.clear()
    # Under the container's limit, with room for Arrow buffers and Python:
    # past it DuckDB spills rather than being killed.
    mem = int(os.environ.get("NBSANDBOX_FETCHER_MEMORY", "0") or 0)
    if mem > 0:
        con.execute(f"SET memory_limit = '{mem * 3 // 4 // (1 << 20)}MiB'")
        con.execute(f"SET temp_directory = {_lit(spill_directory())}")
        spill = int(os.environ.get("NBSANDBOX_FETCHER_SPILL", "0") or 0)
        if spill > 0 and os.environ.get("NBSANDBOX_FETCHER_SPILL_DIR"):
            # A query that would spill more fails, saying so, rather
            # than fill the disk.
            con.execute(f"SET max_temp_directory_size = '{spill // (1 << 20)}MiB'")
    if s3_cas:
        # One setting for every S3 source: the system's CAs and theirs.
        # GLOBAL: unlike the others it is per connection, and each query
        # runs on a cursor of its own.
        with open(SYSTEM_CAS) as f:
            bundle = f.read()
        con.execute(f"SET GLOBAL ca_cert_file = {_lit(_ca_file('s3.pem', bundle, *s3_cas))}")
    if "azure" in loaded:
        # libcurl, which finds the system's CAs (the SDK's default transport
        # doesn't, in this image) and checks the certificate and the name.
        con.execute("SET GLOBAL azure_transport_option_type = 'curl'")
    if azure_cas:
        # Its libcurl reads CURL_CA_INFO, for every Azure Blob source: the
        # system's CAs and theirs.
        with open(SYSTEM_CAS) as f:
            bundle = f.read()
        os.environ["CURL_CA_INFO"] = _ca_file("azure.pem", bundle, *azure_cas)
    if "httpfs" in loaded:
        con.execute(f"SET http_proxy = {_lit(gw['address'])}")
        con.execute("SET http_proxy_username = 'run'")
        con.execute(f"SET http_proxy_password = {_lit(gw['token'])}")
    con.execute(f"SET allowed_directories = [{', '.join(_lit(a) for a in allowed)}]")
    con.execute("SET enable_external_access = false")
    con.execute("SET lock_configuration = true")
    return con, served, apis


def spill_directory():
    """Where DuckDB spills: the fetcher's own folder on disk when it has one
    (NBSANDBOX_FETCHER_SPILL_DIR, writable), else its /tmp, which is in
    memory and so counts toward its limit."""
    d = os.environ.get("NBSANDBOX_FETCHER_SPILL_DIR", "")
    if d and os.path.isdir(d) and os.access(d, os.W_OK):
        return os.path.join(d, "duckdb")
    if d:
        print(f"fetcher: the spill folder {d} isn't writable: spilling to /tmp", file=sys.stderr)
    return "/tmp/duckdb"


class _Auth(fl.ServerMiddlewareFactory):
    def __init__(self, token):
        self.want = ("Bearer " + token).encode()

    def start_call(self, info, headers):
        got = (headers.get("authorization") or [""])[0].encode()
        if not hmac.compare_digest(got, self.want):
            raise fl.FlightUnauthenticatedError("a valid fetcher token is needed")
        return None


# Names a write may give (docs/connect/writes.md): a table as schema.table
# (nbsandboxd checks the connection's list the same way), a path's segments,
# a retry key. Nothing that quotes, escapes, globs or climbs.
TABLE_PART = re.compile(r"^[A-Za-z_][A-Za-z0-9_$]{0,62}$")
PATH_SEGMENT = re.compile(r"^[A-Za-z0-9_][A-Za-z0-9_.=+-]{0,254}$")
WRITE_KEY = re.compile(r"^[A-Za-z0-9_][A-Za-z0-9_.=-]{0,127}$")
MAX_PATH = 1024
MAX_COMMAND = 4096
# A file's format, from its name, as COPY ... TO's options.
FORMATS = {".parquet": "FORMAT parquet", ".csv": "FORMAT csv, HEADER true"}
# The line a write is recorded with (nbsandboxd follows the fetcher's
# output for it: isolation.FetcherRecordPrefix), signed with the run's
# record key, which the notebook never has.
RECORD = "fetcher: write "
MAX_REFUSALS = 100


def check_table(table, listed):
    """A table an append names: exactly one the connection lists. Returns
    its schema and table."""
    if not isinstance(table, str) or not table:
        raise Refused("the table must be a name, schema.table")
    if table not in listed:
        raise Refused(f"{table} isn't one of the tables this connection may append to ({', '.join(listed)})")
    schema, _, name = table.partition(".")
    if not TABLE_PART.match(schema) or not TABLE_PART.match(name):
        raise Refused(f"{table} isn't a name the fetcher writes to (schema.table: letters, digits, _ and $)")
    return schema, name


def check_path(path, prefix, key=None):
    """A file a write names: under the connection's write prefix, no '..',
    a .parquet or .csv name. With key, the key goes into the file's name
    (before its extension), so a retry with the same key writes the same
    object. Returns the path and its COPY options."""
    if not isinstance(path, str) or not path:
        raise Refused("the path must be a file's path in the bucket or container, e.g. exports/daily.parquet")
    if len(path) > MAX_PATH:
        raise Refused(f"the path is longer than {MAX_PATH} characters")
    if DOTDOT.search(path) or "\\" in path:
        raise Refused("paths may not contain '..'")
    if not path.startswith(prefix):
        raise Refused(f"{path} is outside this connection's write prefix ({prefix})")
    segments = path.split("/")
    if any(not PATH_SEGMENT.match(s) for s in segments):
        raise Refused(f"{path} isn't a path the fetcher writes to: segments of letters, digits and _ . = + -, "
                      "separated by single slashes, none starting with '.' or '-'")
    ext = next((e for e in FORMATS if path.endswith(e)), None)
    if ext is None or len(segments[-1]) == len(ext):
        raise Refused(f"{path}: the file's name must end in .parquet or .csv (its format)")
    if key is not None:
        if not isinstance(key, str) or not WRITE_KEY.match(key) or ".." in key:
            raise Refused("key must be 1 to 128 letters, digits and _ . = -, without '..'")
        path = path[: -len(ext)] + "-" + key + ext
        if len(path) > MAX_PATH or not PATH_SEGMENT.match(path.rsplit("/", 1)[-1]):
            raise Refused("the path with its key is too long")
    return path, FORMATS[ext]


class _Put:
    """One write's data from the notebook, received whole before anything is
    written: counted against the run's cap as it arrives, and kept in a file
    of the fetcher's own (its spill folder, or /tmp), so a write refused at
    the cap, or a stream that breaks, never reaches the source."""

    def __init__(self, writes, reader):
        self.writes, self.reader = writes, reader
        self.rows = self.bytes = 0
        self.path = ""

    def receive(self):
        import tempfile

        d = os.path.join(os.path.dirname(spill_directory()), "writes")
        os.makedirs(d, mode=0o700, exist_ok=True)
        fd, self.path = tempfile.mkstemp(dir=d, suffix=".arrow")
        with os.fdopen(fd, "wb") as f, pa.ipc.new_file(f, self.reader.schema) as w:
            for chunk in self.reader:
                b = chunk.data
                if b is None:
                    continue
                n = b.nbytes
                with self.writes.lock:
                    if self.writes.used + n > self.writes.max_bytes:
                        self.writes.full = True
                        raise Refused(self.writes.cap_message())
                    self.writes.used += n
                self.rows += b.num_rows
                self.bytes += n
                w.write_batch(b)

    def batches(self):
        """What was received, as a reader DuckDB scans (read from the file by
        Python: DuckDB's own file access stays off)."""
        f = pa.ipc.open_file(pa.memory_map(self.path))
        return pa.RecordBatchReader.from_batches(f.schema, (f.get_batch(i) for i in range(f.num_record_batches)))

    def close(self):
        if self.path:
            try:
                os.unlink(self.path)
            except OSError:
                pass


class Writes:
    """A run's writes through its fetcher (docs/project/plan-writes.md): one
    DoPut is one write, checked against the run's configuration (which
    nbsandboxd made from the connection's targets and the caller's role),
    built here, and recorded."""

    def __init__(self, cfg, con):
        w = cfg.get("writes") or {}
        self.key = bytes.fromhex(w.get("key") or "")
        self.max_bytes = int(w.get("max_bytes") or 0)
        self.sources = {s["name"]: s for s in cfg.get("sources", [])}
        self.con = con
        self.lock = threading.Lock()
        self.used = 0
        self.full = False
        self.refusals = 0

    def cap_message(self):
        return (f"this run's writes reached their cap ({self.max_bytes} bytes, connections.writes.max_bytes): "
                "no more writes in this run")

    def record(self, entry):
        """Prints the write's record for nbsandboxd (the run's writes and the
        audit log). Notebook-given strings are cut short; JSON escapes them.
        Refusals past MAX_REFUSALS in a run aren't recorded: a notebook can't
        flood the audit log."""
        if entry.get("outcome") == "refused":
            self.refusals += 1
            if self.refusals > MAX_REFUSALS:
                return
        for k in ("name", "target", "reason"):
            if isinstance(entry.get(k), str):
                entry[k] = entry[k][:MAX_PATH]
        payload = json.dumps(entry, separators=(",", ":"), sort_keys=True)
        mac = hmac.new(self.key, payload.encode(), hashlib.sha256).hexdigest() if self.key else ""
        print(f"{RECORD}{mac} {payload}", file=sys.stderr, flush=True)

    def command(self, raw):
        if len(raw) > MAX_COMMAND:
            raise Refused("the write's description is too long")
        try:
            cmd = json.loads(raw)
        except ValueError:
            raise Refused("the write's description isn't JSON") from None
        if not isinstance(cmd, dict) or cmd.get("op") not in ("append", "write_file"):
            raise Refused("a write is append (rows into a table) or write_file (a file into object storage)")
        if not isinstance(cmd.get("name"), str) or not cmd["name"]:
            raise Refused("the write must name a connection")
        return cmd

    def target(self, cmd):
        """Checks a write against the run's configuration: (source, target,
        how to write it). Refused with the reason otherwise."""
        op, name = cmd["op"], cmd["name"]
        src = self.sources.get(name)
        if src is None or src.get("type") not in DATABASES + OBJECT_STORES + ("http",):
            raise Refused(f"this run has no connection named {name!r}")
        typ = src["type"]
        if op == "append" and typ not in DATABASES:
            raise Refused(f"{name} is a {typ} connection: append writes rows into a database's table "
                          "(write_file writes files to object storage)")
        if op == "write_file" and typ not in OBJECT_STORES:
            raise Refused(f"{name} is a {typ} connection: write_file writes files to object storage "
                          "(append writes rows into a database's table)")
        w = src.get("write") or {}
        if w.get("refused"):
            raise Refused(f"{name}: {w['refused']}")
        targets = write_targets(src)
        if targets is None:
            raise Refused(f"{name} is read-only: its owner can make it writable (access read_write, with "
                          + ("write_tables)" if typ in DATABASES else "write_prefix)"))
        if self.full:
            raise Refused(self.cap_message())
        if op == "append":
            if cmd.get("key") is not None:
                raise Refused("append takes no key yet: skipping rows a retry already wrote needs a unique column "
                              "(upserts, a later phase); without a key a retried run appends its rows again")
            schema, table = check_table(cmd.get("table"), targets)
            return src, f"{schema}.{table}", f"{_ident(name)}.{_ident(schema)}.{_ident(table)}"
        path, options = check_path(cmd.get("path"), targets, cmd.get("key"))
        return src, path, (object_root(typ, src.get("settings", {})) + path, options)

    def put(self, raw, reader):
        """One write; returns what was written: rows, bytes, target."""
        entry = {"op": "?", "name": "", "target": "", "rows": 0, "bytes": 0}
        put = _Put(self, reader)
        try:
            cmd = self.command(raw)
            entry.update(op=cmd["op"], name=cmd["name"], target=str(cmd.get("table") or cmd.get("path") or ""))
            src, target, how = self.target(cmd)
            entry.update(type=src["type"], target=target)
            columns = self._columns(reader.schema)
            if cmd["op"] == "append":
                self._check_columns(how, columns)
            put.receive()
            if cmd["op"] == "append":
                self._append(how, columns, put)
            else:
                self._file(how, put)
        except Refused as e:
            entry.update(outcome="refused", reason=str(e), rows=0, bytes=put.bytes)
            self.record(entry)
            raise
        except (duckdb.Error, pa.ArrowException, OSError) as e:
            msg = (str(e).splitlines() or ["the write failed"])[0]
            entry.update(outcome="failed", reason=msg, rows=0, bytes=put.bytes)
            self.record(entry)
            raise
        finally:
            put.close()
        entry.update(outcome="ok", rows=put.rows, bytes=put.bytes)
        self.record(entry)
        return {"rows": put.rows, "bytes": put.bytes, "target": entry["target"]}

    def _columns(self, schema):
        names = list(schema.names)
        if not names:
            raise Refused("the data has no columns")
        if len(set(names)) != len(names):
            raise Refused("the data has two columns with the same name")
        return names

    def _check_columns(self, qualified, names):
        """The data's columns must be the table's (by name; missing ones are
        left to the table's defaults)."""
        cur = self.con.cursor()
        try:
            have = [d[0] for d in cur.execute(f"SELECT * FROM {qualified} LIMIT 0").description]
        finally:
            cur.close()
        extra = [n for n in names if n not in have]
        if extra:
            raise Refused(f"the table has no column{'s' if len(extra) > 1 else ''} {', '.join(extra)} "
                          f"(its columns: {', '.join(have)})")

    def _append(self, qualified, names, put):
        """INSERT INTO the table, in one transaction: all of the rows or none."""
        cols = ", ".join(_ident(n) for n in names)
        cur = self.con.cursor()
        try:
            cur.register("nbs_put", put.batches())
            cur.execute("BEGIN TRANSACTION")
            try:
                cur.execute(f"INSERT INTO {qualified} ({cols}) SELECT {cols} FROM nbs_put")
                cur.execute("COMMIT")
            except BaseException:
                try:
                    cur.execute("ROLLBACK")
                except duckdb.Error:
                    pass
                raise
        finally:
            cur.close()

    def _file(self, how, put):
        """COPY ... TO one object, put whole: S3 completes a multipart upload
        only at its end, so a failed upload leaves no object."""
        url, options = how
        cur = self.con.cursor()
        try:
            cur.register("nbs_put", put.batches())
            cur.execute(f"COPY (SELECT * FROM nbs_put) TO {_lit(url)} ({options})")
        finally:
            cur.close()


class Fetcher(fl.FlightServerBase):
    def __init__(self, location, cfg):
        super().__init__(location, middleware={"auth": _Auth(cfg["token"])})
        self.base, self.served, self.apis = connect(cfg)
        self.parser = duckdb.connect()  # parses only: holds nothing
        self.writes = Writes(cfg, self.base)

    def do_put(self, context, descriptor, reader, writer):
        """A write (docs/connect/writes.md): the descriptor's command says
        what (JSON: op, name, table or path, key), the stream is the data,
        and the answer, in the call's metadata, what was written."""
        if descriptor.descriptor_type != fl.DescriptorType.CMD:
            raise fl.FlightServerError("refused: a write's descriptor is a command")
        try:
            done = self.writes.put(descriptor.command, reader)
        except Refused as e:
            raise fl.FlightServerError(f"refused: {e}") from None
        except (duckdb.Error, pa.ArrowException, OSError) as e:
            raise fl.FlightServerError((str(e).splitlines() or ["the write failed"])[0]) from None
        writer.write(pa.py_buffer(json.dumps(done).encode()))

    def do_get(self, context, ticket):
        sql = ticket.ticket.decode()
        try:
            gate(self.parser, sql)
        except Refused as e:
            raise fl.FlightServerError(f"refused: {e}") from None
        cur = self.base.cursor()
        try:
            reader = cur.execute(sql).to_arrow_reader(BATCH_ROWS)
        except duckdb.Error as e:
            raise fl.FlightServerError(str(e).splitlines()[0]) from None
        return fl.RecordBatchStream(reader)

    def list_actions(self, context):
        return [("connections", "the names this run can read (write: true where it may also write)")]

    def do_action(self, context, action):
        if action.type == "connections":
            yield fl.Result(json.dumps(self.served).encode())
            return
        raise fl.FlightServerError(f"unknown action {action.type!r}")


def main(cfg):
    listen = os.environ.get("NBSANDBOX_FETCHER_LISTEN", "grpc://0.0.0.0:8815")
    try:
        server = Fetcher(listen, cfg)
    except Exception as e:  # a source that can't be attached, a secret that can't be read
        print(f"{START_FAILED}{start_error(e)}", file=sys.stderr)
        sys.exit(1)
    if server.apis:
        http_listen = os.environ.get("NBSANDBOX_FETCHER_HTTP_LISTEN", "0.0.0.0:8816")
        httpapi.serve(http_listen, cfg["token"], server.apis, server.served)
        print(f"fetcher: HTTP APIs {', '.join(sorted(server.apis))} on {http_listen}", file=sys.stderr)
    print(f"fetcher: serving {len(server.served)} source(s) on {listen}", file=sys.stderr)
    server.serve()


if __name__ == "__main__":
    import start

    main(start.config())
