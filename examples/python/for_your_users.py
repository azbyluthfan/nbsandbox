# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""A backend that runs notebooks for its users (docs/connect/per-run-credentials.md), end to end.

1. With the user's token, the backend creates the user's space with its own
   app as a member (write), in one call that a retry can't repeat
   (Idempotency-Key).
2. The space names `people`: an HTTP API that takes each run's own
   credential. The app binds its connection, which keeps no secret.
3. The app starts a run with the user's own (short-lived) token: the API sees
   it, the notebook never does. A retry with a refreshed token returns the
   same run; a token that would expire before the run's time limit fails the
   run before any code runs.
4. It shows the run sizes the operator offers, if any.

Needs Python 3.9+ and requests, and connections on with httpbin.org allowed
(its /bearer answers whether a bearer token came). Against the development
stack, from the repo:

    NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=httpbin.org make up
    export NBSANDBOX_URL=http://127.0.0.1:8080
    export NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=alice-dev-password      # the user
    export NBSANDBOX_APP=bob NBSANDBOX_APP_PASSWORD=bob-dev-password        # the backend's own identity
    python examples/python/for_your_users.py

With an identity provider, the user's calls use their exchanged token
(docs/auth/overview.md), the app's its client credentials, and the "user token" below
is what your own API accepts for that user.
"""

from __future__ import annotations

import datetime as dt
import os
import pathlib
import sys
import time
import uuid

import requests

HERE = pathlib.Path(__file__).resolve().parent.parent / "notebooks"
URL = os.environ.get("NBSANDBOX_URL", "http://127.0.0.1:8080").rstrip("/")
API = os.environ.get("EXAMPLE_API_URL", "https://httpbin.org/")


def session(user: str, password: str) -> requests.Session:
    s = requests.Session()
    s.auth = (user, password)
    return s


def check(r: requests.Response, *ok: int) -> requests.Response:
    if r.status_code not in ok:
        sys.exit(f"{r.request.method} {r.request.url}: {r.status_code} {r.text}")
    return r


def wait(s: requests.Session, space: str, run: str) -> dict:
    while True:
        r = check(s.get(f"{URL}/v1/spaces/{space}/runs/{run}/result", params={"wait": "50s"}), 200, 202)
        if r.status_code == 200:
            return r.json()
        time.sleep(1)


def credential(token: str, valid_for: dt.timedelta) -> dict:
    exp = dt.datetime.now(dt.timezone.utc) + valid_for
    return {"value": token, "expires_at": exp.isoformat(timespec="seconds")}


def main() -> None:
    user_name, app_name = os.environ.get("NBSANDBOX_USER", "alice"), os.environ.get("NBSANDBOX_APP", "bob")
    user = session(user_name, os.environ.get("NBSANDBOX_PASSWORD", "alice-dev-password"))
    app = session(app_name, os.environ.get("NBSANDBOX_APP_PASSWORD", "bob-dev-password"))

    # 1. The user's space, with the app in it from the start. A retry with the
    # same key returns the same space.
    key = str(uuid.uuid4())
    body = {"name": f"for {user_name} {time.strftime('%H:%M:%S')}", "members": [{"principal": app_name, "role": "write"}]}
    space = check(user.post(f"{URL}/v1/spaces", json=body, headers={"Idempotency-Key": key}), 201).json()["id"]
    again = check(user.post(f"{URL}/v1/spaces", json=body, headers={"Idempotency-Key": key}), 200).json()["id"]
    print(f"{user_name}'s space {space}, with {app_name} as a member (a retry returned {'the same' if again == space else 'another!'})")
    conn = None
    try:
        with open(HERE / "as_the_user.ipynb", "rb") as nb:
            check(user.post(f"{URL}/v1/spaces/{space}/files", files={"file": nb}), 201)

        # 2. The name people: the space declares it, the app binds its own
        # connection, which takes each run's credential and keeps none.
        check(user.put(f"{URL}/v1/spaces/{space}/names",
                       json={"default_environment": "dev", "environments": ["dev"], "names": {"people": "http"}}), 200)
        conn = check(app.post(f"{URL}/v1/connections", json={
            "name": f"people-{uuid.uuid4().hex[:6]}", "type": "http",
            "settings": {"url": API, "credential": "per_run"}}), 201).json()["id"]
        check(app.put(f"{URL}/v1/spaces/{space}/connections", json={"environments": {"dev": {"people": conn}}}), 200)

        # 3. A run as the user: the app sends the user's token with it.
        token = f"user-token-{uuid.uuid4().hex[:8]}"
        run_key = str(uuid.uuid4())
        req = {"notebook": "as_the_user.ipynb", "connection_credentials": {"people": credential(token, dt.timedelta(hours=1))}}
        run = check(app.post(f"{URL}/v1/spaces/{space}/runs", json=req, headers={"Idempotency-Key": run_key}), 201).json()
        # A retry after a timeout, with a refreshed token: the same run.
        req["connection_credentials"]["people"] = credential(token + "-refreshed", dt.timedelta(hours=1))
        same = check(app.post(f"{URL}/v1/spaces/{space}/runs", json=req, headers={"Idempotency-Key": run_key}), 200).json()
        result = wait(app, space, run["id"])
        print(f"run as {user_name}: {result['status']}, output {result.get('output')} (the retry returned {'the same run' if same['id'] == run['id'] else 'another!'})")

        # A token that would expire before the run's time limit: refused before any code runs.
        short = {"notebook": "as_the_user.ipynb", "connection_credentials": {"people": credential(token, dt.timedelta(seconds=30))}}
        early = check(app.post(f"{URL}/v1/spaces/{space}/runs", json=short), 201).json()
        wait(app, space, early["id"])
        done = check(app.get(f"{URL}/v1/spaces/{space}/runs/{early['id']}"), 200).json()
        print(f"with a 30-second token: {done['status']} ({done.get('error_kind')}): {done.get('message')}")
        missing = app.post(f"{URL}/v1/spaces/{space}/runs", json={"notebook": "as_the_user.ipynb"})
        print(f"without the user's token: {missing.status_code} {missing.json()['error']['message']}")

        # 4. The sizes the operator offers (limits.sizes).
        rt = check(user.get(f"{URL}/v1/runtime"), 200).json()
        sizes = rt.get("sizes") or {}
        print("run sizes:", ", ".join(f"{n} ({s['memory_bytes'] >> 20} MiB, {s['cpus']} CPU)" for n, s in sorted(sizes.items()))
              or "one size for every run (no limits.sizes)")
    finally:
        user.delete(f"{URL}/v1/spaces/{space}")
        if conn:
            app.delete(f"{URL}/v1/connections/{conn}")


if __name__ == "__main__":
    main()
