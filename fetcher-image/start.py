# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""The fetcher's entry point: reads the configuration, then starts the full
fetcher (DuckDB and Arrow Flight, for SQL sources and HTTP APIs) or, for a
run that reads only HTTP APIs (http_only), the HTTP proxy alone, which loads
neither DuckDB nor Arrow (docs/project/plan-v0.6.md, V7)."""

import json
import os
import sys
import threading

START_FAILED = "fetcher: can't start: "


def config():
    # The configuration comes in the environment (Docker) or a file (a
    # mounted Secret); from the environment, it is dropped once read.
    raw = os.environ.pop("NBSANDBOX_FETCHER_CONFIG_JSON", "")
    if raw:
        return json.loads(raw)
    with open(os.environ.get("NBSANDBOX_FETCHER_CONFIG", "/etc/nbsandbox-fetcher/config.json")) as f:
        return json.load(f)


def http_only(cfg):
    import httpapi

    gw = dict(cfg["gateway"])
    # On Kubernetes the worker resolves the gateway (fetchers have no DNS).
    gw["address"] = os.environ.get("NBSANDBOX_FETCHER_GATEWAY") or gw["address"]
    credentials = httpapi.Credentials(os.environ.pop("NBSANDBOX_FETCHER_CREDENTIALS_JSON", ""),
                                      os.environ.get("NBSANDBOX_FETCHER_CREDENTIALS", ""))
    try:
        apis = httpapi.apis_from(cfg, gw, credentials)
        listen = os.environ.get("NBSANDBOX_FETCHER_HTTP_LISTEN", "0.0.0.0:8816")
        httpapi.serve(listen, cfg["token"], apis)
    except Exception as e:  # a certificate or a secret that can't be read, a port taken
        print(f"{START_FAILED}{' '.join(str(e).split())}", file=sys.stderr)
        sys.exit(1)
    print(f"fetcher: HTTP APIs {', '.join(sorted(apis))} on {listen}", file=sys.stderr)
    print(f"fetcher: serving {len(apis)} source(s), HTTP only", file=sys.stderr)
    threading.Event().wait()


if __name__ == "__main__":
    c = config()
    if c.get("http_only"):
        http_only(c)
    else:
        import fetcher

        fetcher.main(c)
