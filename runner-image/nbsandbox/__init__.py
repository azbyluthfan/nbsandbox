# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""nbsandbox: a notebook's side of the input/output contract.

    import nbsandbox

    params = nbsandbox.parameters()        # the caller's JSON values
    ...
    nbsandbox.output({"forecast": forecast, "model": {"mape": 0.07}})

parameters() returns the run's parameters as parsed JSON: the values sent,
with object keys sorted. papermill also injects each top-level key as a
variable in the cell after the one tagged "parameters"; use parameters()
when you need the JSON itself (big integers, or keys you didn't declare).

output(value) records the value the run returns to its caller. It accepts any
JSON-serialisable value and converts the usual data-science types:

    numpy numbers and booleans      -> numbers and booleans
    numpy arrays                    -> (nested) lists
    pandas DataFrame                -> list of records ({"column": value, ...})
    pandas Series, Index            -> lists
    datetime, date, time, Timestamp -> ISO 8601 strings
    Decimal                         -> numbers
    tuples, sets                    -> lists
    NaN, Infinity                   -> null (JSON has no NaN)

Anything else (bytes, arbitrary objects, dict keys that aren't strings or
numbers) raises TypeError in the calling cell, so the run fails with a clear
traceback. Calling output() again replaces the earlier value. The value is
only returned to the caller if the run succeeds.

A notebook returns its result in one of two ways, fixed by its contract
(or, without one, by which of the two it calls):

    nbsandbox.output(value)          # one value
    nbsandbox.emit(item)             # a stream: call once per item, as each is ready
    nbsandbox.emit(item, total=8)    # ... optionally saying how many to expect

A streamed output's items reach callers following the run as soon as each
is emitted, and the run's result is the list of them. Calling the other
function than the run's mode raises in that cell. Items convert like
output() values, at most 64 KiB each, and emit() waits briefly rather than
send more than 10 a second.

    nbsandbox.progress(0.4, "3 of 8 regions")   # 0.0 to 1.0, for callers watching

progress() never affects the result.

A notebook reads external data by the names its space binds (crm, lake...),
never a host or a password (docs/connect/overview.md):

    df = nbsandbox.sql("SELECT region, sum(amount) FROM crm.orders GROUP BY 1")  # a DataFrame
    for batch in nbsandbox.stream("SELECT * FROM lake.parquet('events/*.parquet')"):
        ...                                     # pyarrow RecordBatches, a few MB each
    nbsandbox.connections()                     # [{"name": "crm", "type": "postgresql"}, ...]

One SELECT per call; the run's fetcher holds the credentials and answers
over Arrow Flight (NBSANDBOX_FETCHER, NBSANDBOX_FETCHER_TOKEN).

Through a connection its owner made writable, a run whose caller may write
in the space writes back (docs/connect/writes.md):

    nbsandbox.write_file(df, "lake", "exports/daily.parquet")   # or .csv: one object, replaced if it exists
    nbsandbox.write_file(df, "lake", "exports/daily.parquet", key="2026-12-16")   # exports/daily-2026-12-16.parquet
    nbsandbox.append(df, "crm", "public.scores")                 # rows into a listed table, all or none
    nbsandbox.append(df, "crm", "public.scores", key=["id"])     # only rows whose key the table doesn't have
    nbsandbox.upsert(df, "crm", "public.scores", key=["id"])     # those, and the others updated
    nbsandbox.create_table(df, "crm", "reports.daily", key=["id"])   # a new table with df's columns (no rows)

Each takes a pandas DataFrame (its index isn't written) or a pyarrow Table,
and returns what was written: {"rows": ..., "bytes": ..., "target": ...},
and for a table also "inserted", "updated" and "skipped" (None where the
database doesn't tell them apart). A refused or failed write raises
nbsandbox.WriteError, saying why. Without a key, writes aren't idempotent:
a retried run appends its rows again. A key makes a retry safe: a file's
retry overwrites the same object, a keyed append skips the rows already
there. The key must be the table's primary key or a unique constraint.
create_table makes a table in a schema the connection lists in its
create_schemas, with the data's columns and types (and key as its primary
key), and writes no rows: append them after. A table already there as asked
is left as it is ({"created": False, ...}), so a retry is safe.

HTTP APIs are called by the notebook's own code, through the fetcher, which
adds the credential (NBSANDBOX_FETCHER_HTTP):

    api = nbsandbox.http("events")              # a requests.Session for the connection
    api.get("orders", params={"since": "2026-11-01"}).json()
    c = nbsandbox.connection("events")          # c.url, c.token, c.headers: for other clients and SDKs

In an interactive session (NBSANDBOX_SESSION is set) there is no caller:
output(), emit() and progress() also show, under the cell, what a run would
return, and write it to a scratch folder in /tmp, as a run would to its
folder; NBSANDBOX_OUTPUT_DIR is a scratch folder too.
"""

import datetime as _dt
import decimal as _decimal
import json as _json
import math as _math
import os as _os
import time as _time

__all__ = ["parameters", "output", "emit", "progress", "sql", "stream", "connections", "connection", "http",
           "write_file", "append", "upsert", "create_table", "QueryError", "WriteError", "APIError", "Connection"]

_MAX_DEPTH = 64


def _run_dir():
    return _os.environ.get("NBSANDBOX_RUN_DIR", "/run")


def _max_output():
    try:
        return int(_os.environ.get("NBSANDBOX_MAX_OUTPUT", str(1 << 20)))
    except ValueError:
        return 1 << 20


def parameters():
    """The run's parameters as a dict (empty if none were sent)."""
    path = _os.path.join(_run_dir(), ".nbsandbox-params.json")
    try:
        with open(path, encoding="utf-8") as f:
            value = _json.load(f)
    except FileNotFoundError:
        return {}
    return value if isinstance(value, dict) else {}


def _jsonable(v, depth=0):
    if depth > _MAX_DEPTH:
        raise ValueError(f"nbsandbox.output: value is nested deeper than {_MAX_DEPTH} levels")
    if v is None or isinstance(v, (bool, str)):
        return v
    if isinstance(v, int):
        return v
    if isinstance(v, float):
        return v if _math.isfinite(v) else None
    if isinstance(v, _decimal.Decimal):
        return _jsonable(float(v), depth) if v.is_finite() else None
    if isinstance(v, (_dt.datetime, _dt.date, _dt.time)):
        return v.isoformat()
    if isinstance(v, dict):
        out = {}
        for k, x in v.items():
            if isinstance(k, bool) or not isinstance(k, (str, int, float)):
                raise TypeError(f"nbsandbox.output: dict keys must be strings or numbers, got {type(k).__name__}")
            out[str(k)] = _jsonable(x, depth + 1)
        return out
    if isinstance(v, (list, tuple, set, frozenset)):
        return [_jsonable(x, depth + 1) for x in v]

    # numpy and pandas, without importing them unless the value is one.
    mod = type(v).__module__ or ""
    if mod.startswith("numpy"):
        if hasattr(v, "tolist"):  # ndarray and numpy scalars
            return _jsonable(v.tolist(), depth)
    if mod.startswith("pandas"):
        name = type(v).__name__
        if name == "DataFrame":
            return [_jsonable(r, depth + 1) for r in v.to_dict(orient="records")]
        if name in ("Series", "Index", "DatetimeIndex", "RangeIndex"):
            return _jsonable(v.tolist(), depth)
        if name == "Timestamp":
            return v.isoformat()
        if name in ("NaTType", "NAType"):
            return None
        if name == "Timedelta":
            return v.isoformat()
    raise TypeError(f"nbsandbox.output: can't convert {type(v).__module__}.{type(v).__name__} to JSON; "
                    "convert it to numbers, strings, lists or dicts first")


def _in_session():
    return bool(_os.environ.get("NBSANDBOX_SESSION"))


def _show(label, value):
    """In a session: shows what a run would have recorded, under the cell."""
    if not _in_session():
        return
    text = _json.dumps(value, ensure_ascii=False, allow_nan=False, indent=2)
    if len(text) > 4000:
        text = text[:4000] + "\n..."
    print(f"[nbsandbox.{label}, shown here in a session; a run returns it to its caller]\n{text}")


def _mode():
    return _os.environ.get("NBSANDBOX_OUTPUT_MODE", "single")


def output(value):
    """Record value as the run's result for the caller (replaces any earlier one)."""
    if _mode() == "stream":
        raise RuntimeError("nbsandbox.output: this notebook returns a stream of items (its contract, or its calls to "
                           "nbsandbox.emit, say so); send each item with nbsandbox.emit instead")
    data = _json.dumps(_jsonable(value), ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf-8")
    limit = _max_output()
    if len(data) > limit:
        raise ValueError(f"nbsandbox.output: the value is {len(data)} bytes; the limit is {limit}. "
                         "Write large results to a file in NBSANDBOX_OUTPUT_DIR (an artifact) instead")
    run_dir = _run_dir()
    tmp = _os.path.join(run_dir, ".nbsandbox-output.tmp")
    with open(tmp, "wb") as f:
        f.write(data)
    _os.replace(tmp, _os.path.join(run_dir, "output.json"))
    _show("output", _json.loads(data))


# One JSON line per event, read by nbsandboxd while the run works.
_EVENTS_FILE = ".nbsandbox-events.jsonl"
_MAX_EVENT = 64 << 10


def _append_event(event):
    line = _json.dumps(event, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf-8") + b"\n"
    if len(line) > _MAX_EVENT:
        raise ValueError(f"nbsandbox: an event is {len(line)} bytes; the limit is {_MAX_EVENT}. "
                         "Emit a summary, or write the details to a file in NBSANDBOX_OUTPUT_DIR")
    fd = _os.open(_os.path.join(_run_dir(), _EVENTS_FILE), _os.O_WRONLY | _os.O_APPEND | _os.O_CREAT, 0o600)
    try:
        _os.write(fd, line)  # one write: whole lines, even with the runner writing too
    finally:
        _os.close(fd)


_ITEMS_PER_SECOND = 10
_last_emit = [0.0]


def emit(item, total=None):
    """Send one item of the run's output: callers following the run get it now,
    and the result is the list of items. total, if given, is how many to expect."""
    # A session has no contract to fix the mode: emit() shows its items there,
    # as output() shows its value.
    if _mode() != "stream" and not _in_session():
        raise RuntimeError("nbsandbox.emit: this notebook returns one value (its contract says so); "
                           "return it with nbsandbox.output, or declare {\"mode\": \"stream\"} in its contract")
    if total is not None and (isinstance(total, bool) or not isinstance(total, int) or total < 1):
        raise ValueError("nbsandbox.emit: total must be a positive whole number")
    event = {"kind": "item", "item": _jsonable(item)}
    if total is not None:
        event["total"] = total
    # Pace to the rate nbsandboxd accepts, rather than have items refused.
    wait = _last_emit[0] + 1 / _ITEMS_PER_SECOND - _time.monotonic()
    if wait > 0:
        _time.sleep(wait)
    _append_event(event)
    _last_emit[0] = _time.monotonic()
    _show("emit", event)


def progress(fraction, message=""):
    """Report how far the run is (0.0 to 1.0), with an optional message."""
    if isinstance(fraction, bool) or not isinstance(fraction, (int, float)) or not 0 <= fraction <= 1:
        raise ValueError("nbsandbox.progress: fraction must be a number from 0 to 1")
    if not isinstance(message, str):
        raise TypeError("nbsandbox.progress: message must be a string")
    _append_event({"kind": "progress", "fraction": float(fraction), "message": message[:1000]})
    if _in_session():
        print(f"[nbsandbox.progress] {fraction:.0%} {message[:200]}".rstrip())


class QueryError(Exception):
    """A query the fetcher refused or its source failed; the message says why."""


_flight = []


def _fetcher():
    addr = _os.environ.get("NBSANDBOX_FETCHER", "")
    if not addr:
        if _os.environ.get("NBSANDBOX_FETCHER_HTTP"):
            raise QueryError("this run reads only HTTP APIs: call them with nbsandbox.http(name); there is nothing to query in SQL")
        raise QueryError("this run reads no connections: its space binds no names, or connections are off")
    if not _flight:
        import pyarrow.flight as fl

        token = _os.environ.get("NBSANDBOX_FETCHER_TOKEN", "")
        opts = fl.FlightCallOptions(headers=[(b"authorization", ("Bearer " + token).encode())])
        # Keepalive: a fetcher that vanishes without closing its connections
        # (a lost node, a force-deleted Pod) fails a waiting query within
        # minutes, not at the run's time limit. Not more often than gRPC
        # servers accept on a quiet stream (5 minutes): a long query that
        # sends nothing for a while must not be cut off.
        _flight.append((fl, fl.FlightClient(addr, generic_options=[
            ("grpc.keepalive_time_ms", 360_000), ("grpc.keepalive_timeout_ms", 20_000)]), opts))
    return _flight[0]


def _reader(query):
    if not isinstance(query, str) or not query.strip():
        raise TypeError("nbsandbox.sql: query must be a non-empty string")
    fl, client, opts = _fetcher()
    try:
        return client.do_get(fl.Ticket(query.encode()), opts)
    except fl.FlightError as e:
        raise QueryError(_flight_message(e)) from None


def _flight_message(e):
    import pyarrow.flight as fl

    if isinstance(e, fl.FlightUnavailableError):
        # The transport, not the query: gRPC's own words (and addresses)
        # tell a notebook nothing it can act on.
        return ("the fetcher can't be reached: it stopped (for example, it ran out of memory) or its connection broke. "
                "This run's queries can't work any more; a session's work again once you start a new session")
    msg = str(e).split(". Detail:")[0].split("gRPC client debug context")[0].strip()
    return msg.removeprefix("Flight error: ").strip() or "the fetcher failed"


def sql(query):
    """Run one SELECT on the space's names; the result as a pandas DataFrame."""
    fl, _, _ = _fetcher()
    try:
        return _reader(query).read_pandas()
    except fl.FlightError as e:
        raise QueryError(_flight_message(e)) from None


def stream(query):
    """Run one SELECT and yield its result as pyarrow RecordBatches, as they come."""
    fl, _, _ = _fetcher()
    reader = _reader(query)
    try:
        for chunk in reader:
            yield chunk.data
    except fl.FlightError as e:
        raise QueryError(_flight_message(e)) from None


class WriteError(QueryError):
    """A write the fetcher refused (a read-only connection, a target not
    listed, a path outside the prefix, the caller can't write in the space,
    writes off, the run's cap reached) or its source failed; the message
    says why."""


def _arrow_table(data, fn):
    import pyarrow as pa

    if isinstance(data, pa.Table):
        return data
    if isinstance(data, pa.RecordBatch):
        return pa.Table.from_batches([data])
    if (type(data).__module__ or "").startswith("pandas") and type(data).__name__ == "DataFrame":
        return pa.Table.from_pandas(data, preserve_index=False)
    raise TypeError(f"nbsandbox.{fn}: data must be a pandas DataFrame or a pyarrow Table, got {type(data).__name__}")


def _put(fn, data, command, rows=True):
    """One write through the fetcher: the command, then data's rows (or,
    with rows False, only its columns)."""
    for k, v in command.items():
        if k == "key" and fn in ("append", "upsert", "create_table"):
            if isinstance(v, (list, tuple)) and v and all(isinstance(c, str) for c in v):
                command[k] = list(v)
            elif v is not None and not isinstance(v, str):
                raise TypeError(f"nbsandbox.{fn}: key must be a column's name or a list of them")
        elif v is not None and not isinstance(v, str):
            raise TypeError(f"nbsandbox.{fn}: {k} must be a string")
    if not command.get("name"):
        raise TypeError(f"nbsandbox.{fn}: name must be a connection's name")
    table = _arrow_table(data, fn)
    if fn == "create_table" and command.get("key") is not None:
        key = [command["key"]] if isinstance(command["key"], str) else command["key"]
        for k in key:
            n = table.column(k).null_count if k in table.column_names else 0
            if n:
                raise WriteError(f"key column {k} has {n} null{'s' if n > 1 else ''} in the data: "
                                 "a key's columns are NOT NULL, so these rows couldn't be appended")
    fl, client, opts = _fetcher()
    cmd = _json.dumps({k: v for k, v in command.items() if v is not None}).encode()
    try:
        writer, meta = client.do_put(fl.FlightDescriptor.for_command(cmd), table.schema, opts)
        if rows:
            writer.write_table(table, max_chunksize=65536)
        writer.done_writing()
        answer = meta.read()
        writer.close()
    except fl.FlightError as e:
        raise WriteError(_flight_message(e)) from None
    if answer is None:
        raise WriteError("the fetcher didn't say what it wrote")
    return _json.loads(answer.to_pybytes())


def write_file(data, name, path, key=None):
    """Write data as one file (.parquet or .csv, from path's name) to the
    object storage connection called name, at path (under its write prefix).
    An existing object is replaced. With key, the key goes into the file's
    name, so a retry with the same key replaces the same object."""
    return _put("write_file", data, {"op": "write_file", "name": name, "path": path, "key": key})


def append(data, name, table, key=None):
    """Append data's rows to table (schema.table, one the connection lists)
    of the database connection called name, in one transaction: all of them
    or none. Columns match by name; the table's defaults fill the others.
    With key (a column or a list of them: the table's primary key or a
    unique constraint), rows whose key the table already has are skipped,
    so a retry writes nothing twice."""
    return _put("append", data, {"op": "append", "name": name, "table": table, "key": key})


def upsert(data, name, table, key):
    """Insert data's rows into table, and update the rows whose key (a
    column or a list of them: the table's primary key or a unique
    constraint) it already has, setting the data's other columns; in one
    transaction. The connection must list the table in its upsert_tables."""
    if key is None:
        raise TypeError("nbsandbox.upsert: key is the column, or columns, that say which rows are already there")
    return _put("upsert", data, {"op": "upsert", "name": name, "table": table, "key": key})


def create_table(data, name, table, key=None):
    """Create table (schema.table, in a schema the database connection
    called name lists in its create_schemas) with data's columns: their
    names, and types from theirs (integers, floats, booleans, text,
    decimals, dates, timestamps, binary). With key (a column or a list of
    them), those columns are NOT NULL and the table's primary key, so keyed
    appends and upserts can use it. No rows are written: append them after.
    A table already there with these columns (types of the same kind) and
    key is left as it is: {"created": False, ...}; one that differs is
    refused, saying how. Returns {"created", "target", "columns": [{"name",
    "type"}], "key"}."""
    return _put("create_table", data, {"op": "create_table", "name": name, "table": table, "key": key}, rows=False)


def connections():
    """The names this run can read, and their type: [{"name": ..., "type": ...}];
    "write": true on those it may also write."""
    if not _os.environ.get("NBSANDBOX_FETCHER") and _os.environ.get("NBSANDBOX_FETCHER_HTTP"):
        # A fetcher for HTTP APIs only (no SQL, no Arrow Flight): it lists
        # the run's names on its HTTP port.
        import urllib.request

        req = urllib.request.Request(_os.environ["NBSANDBOX_FETCHER_HTTP"].rstrip("/") + "/_connections",
                                     headers={"X-Nbsandbox-Token": _os.environ.get("NBSANDBOX_FETCHER_TOKEN", "")})
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return _json.loads(r.read())
        except OSError as e:
            raise APIError(f"the fetcher can't be reached: {e}") from None
    fl, client, opts = _fetcher()
    try:
        results = list(client.do_action(fl.Action("connections", b""), opts))
    except fl.FlightError as e:
        raise QueryError(_flight_message(e)) from None
    return _json.loads(results[0].body.to_pybytes()) if results else []


class APIError(Exception):
    """A request the fetcher itself refused or couldn't forward (not the API's
    own answer): a name the run doesn't have, a path outside the connection's
    URL, an API that can't be reached. The message says why."""


class Connection:
    """An HTTP connection, for clients other than nbsandbox.http(): call url
    (with paths under it) and send headers, or give token to an SDK as its
    API key. The credential itself stays in the fetcher."""

    def __init__(self, name, type_, url, token):
        self.name, self.type, self.url, self.token = name, type_, url, token
        self.headers = {"X-Nbsandbox-Token": token}

    def __repr__(self):
        return f"Connection(name={self.name!r}, type={self.type!r}, url={self.url!r})"


def connection(name):
    """The HTTP connection called name: its url (the fetcher's address for it),
    token and headers."""
    if not isinstance(name, str) or not name:
        raise TypeError("nbsandbox.connection: name must be a non-empty string")
    known = {c["name"]: c["type"] for c in connections()}
    if name not in known:
        raise APIError(f"this run has no connection named {name!r} (its names: {', '.join(sorted(known)) or 'none'})")
    if known[name] != "http":
        raise APIError(f"{name!r} is a {known[name]} connection: read it with nbsandbox.sql() or nbsandbox.stream()")
    base = _os.environ.get("NBSANDBOX_FETCHER_HTTP", "")
    if not base:
        raise APIError("this run has no fetcher address for HTTP APIs (NBSANDBOX_FETCHER_HTTP)")
    from urllib.parse import quote

    return Connection(name, "http", base.rstrip("/") + "/" + quote(name, safe="") + "/",
                      _os.environ.get("NBSANDBOX_FETCHER_TOKEN", ""))


def http(name):
    """A requests.Session for the HTTP connection called name. Paths are
    relative to the connection's URL ("orders", or "/orders"); everything
    else is requests' own (params, json, stream=True for server-sent events)."""
    import requests

    c = connection(name)

    class _Session(requests.Session):
        def request(self, method, url, *args, **kwargs):
            if "://" in str(url):
                raise ValueError(f"nbsandbox.http({c.name!r}): give a path under the connection's URL, not a full URL")
            r = super().request(method, c.url + str(url).lstrip("/"), *args, **kwargs)
            if r.headers.get("X-Nbsandbox-Error") == "fetcher":
                try:
                    msg = r.json().get("error") or r.text
                except ValueError:
                    msg = r.text
                raise APIError(f"{c.name}: {msg}")
            return r

    sess = _Session()
    sess.headers.update(c.headers)
    sess.trust_env = False  # never a proxy from the environment: the fetcher is the way out
    return sess
