# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""nbsandbox execution wrapper (runs inside the runner container).

Runs one notebook with papermill, renders it to HTML, reads this container's
own cgroup counters, and writes a machine-readable status file. nbsandboxd uses
the status file to classify the run.

Usage:
    nbsandbox_runner.py <notebook name, for messages only>

Environment:
    NBSANDBOX_RUN_ID      run UUID
    NBSANDBOX_RUN_DIR     this run's folder (default /run); the only folder
                        outputs are written to
    NBSANDBOX_SPACE_DIR   the space's files, the working directory (default
                        /space; read-only for function invocations)
    NBSANDBOX_NPROC       if set, RLIMIT_NPROC for the run: the process limit
                        inside a sandbox with its own kernel (gVisor on
                        Kubernetes), where the node's pids limit can't be used
    NBSANDBOX_LOG_CAP     bytes of log nbsandboxd keeps; the kernel stops
                        sending stdout/stderr past twice this (kernel_startup.py)

Files in the run directory:
    input.ipynb            input: the notebook as it was when the run was submitted
                           (a Python script: wrapped as a notebook by nbsandboxd)
    .nbsandbox-params.json   input: papermill parameters (optional)
    output.json            the value the notebook returned with nbsandbox.output
    output.ipynb           executed notebook, saved after every cell
    output.html            rendered notebook (if rendering worked)
    .nbsandbox-status.json   output: this wrapper's report
    .nbsandbox-events.jsonl  output: cell starts and ends, and the notebook's
                             nbsandbox.emit() / progress() calls, as they happen

Exit codes:
    0   notebook executed successfully (rendering may still have failed)
    10  a cell raised an exception
    11  the kernel died
    12  wrapper error (bad input, papermill failure outside a cell)
    143 stopped by SIGTERM
"""

import io
import json
import logging
import os
import re
import resource
import signal
import sys
import tempfile
import threading
import time

STATUS_SCHEMA_VERSION = 2  # 2: outputs in NBSANDBOX_RUN_DIR, input is input.ipynb
EXIT_OK, EXIT_EXEC_ERROR, EXIT_DEAD_KERNEL, EXIT_WRAPPER_ERROR = 0, 10, 11, 12
CGROUP_DIR = "/sys/fs/cgroup"

_RUN_ID_RE = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

_status_path = None
_started = time.time()
# When each step began, in seconds since the epoch (nbsandboxd lines them up
# with its own timestamps to show where a run's time goes): the wrapper,
# its imports done, the kernel ready (its first cell starting), execution
# and rendering done.
_marks = {"wrapper_started": _started}


def mark(name):
    _marks.setdefault(name, time.time())


def _now():
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())


def _read_kv(path):
    """Parse a cgroup 'key value' file into a dict of ints; None if unreadable."""
    try:
        out = {}
        with open(path) as f:
            for line in f:
                parts = line.split()
                if len(parts) == 2:
                    out[parts[0]] = int(parts[1])
        return out
    except (OSError, ValueError):
        return None


def _read_int(path):
    try:
        with open(path) as f:
            return int(f.read().strip())
    except (OSError, ValueError):
        return None


def _memory_now():
    """Current memory use of this container: cgroup v2, else v1 (gVisor
    emulates v1 directories with only a few files)."""
    v = _read_int(os.path.join(CGROUP_DIR, "memory.current"))
    return v if v is not None else _read_int(os.path.join(CGROUP_DIR, "memory", "memory.usage_in_bytes"))


class MemorySampler:
    """Samples memory use when the cgroup keeps no peak (gVisor has neither
    memory.peak nor memory.max_usage_in_bytes). A sampled peak can miss a
    spike shorter than the interval; the status says it was sampled."""

    def __init__(self, interval=0.2):
        self.peak = None
        self._interval = interval
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._run, name="memory-sampler", daemon=True)

    def sample(self):
        v = _memory_now()
        if v is not None and (self.peak is None or v > self.peak):
            self.peak = v

    def _run(self):
        while not self._stop.is_set():
            self.sample()
            self._stop.wait(self._interval)

    def start(self):
        self._thread.start()
        return self

    def stop(self):
        self._stop.set()
        self.sample()


_sampler = None  # a MemorySampler, while one runs


def needs_sampling():
    return (_read_int(os.path.join(CGROUP_DIR, "memory.peak")) is None
            and _read_int(os.path.join(CGROUP_DIR, "memory", "memory.max_usage_in_bytes")) is None
            and _memory_now() is not None)


def cgroup_counters():
    mem_events = _read_kv(os.path.join(CGROUP_DIR, "memory.events")) or {}
    pids_events = _read_kv(os.path.join(CGROUP_DIR, "pids.events")) or {}
    cpu_stat = _read_kv(os.path.join(CGROUP_DIR, "cpu.stat")) or {}
    peak = _read_int(os.path.join(CGROUP_DIR, "memory.peak"))
    if peak is None:  # cgroup v1
        peak = _read_int(os.path.join(CGROUP_DIR, "memory", "memory.max_usage_in_bytes"))
    sampled = False
    if peak is None and _sampler is not None:
        _sampler.sample()
        peak, sampled = _sampler.peak, _sampler.peak is not None
    cpu = cpu_stat.get("usage_usec")
    if cpu is None:  # cgroup v1: nanoseconds
        ns = _read_int(os.path.join(CGROUP_DIR, "cpuacct", "cpuacct.usage"))
        cpu = ns // 1000 if ns is not None else None
    limit = _read_int(os.path.join(CGROUP_DIR, "memory.max"))
    if limit is None:
        limit = _read_int(os.path.join(CGROUP_DIR, "memory", "memory.limit_in_bytes"))
    if sampled and limit is not None and peak > limit:
        peak = limit  # gVisor's usage counter can read above the limit
    out = {
        "oom": mem_events.get("oom"),
        "oom_kill": mem_events.get("oom_kill"),
        "memory_peak_bytes": peak,
        "memory_max_bytes": limit,
        "pids_max_events": pids_events.get("max"),
        "cpu_usage_usec": cpu,
    }
    if sampled:
        out["memory_peak_sampled"] = True
    return out


def write_status(state, **fields):
    status = {
        "schema_version": STATUS_SCHEMA_VERSION,
        "run_id": os.environ.get("NBSANDBOX_RUN_ID"),
        "state": state,
        "started_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(_started)),
        "finished_at": _now(),
        "python_version": sys.version.split()[0],
        "cgroup": cgroup_counters(),
        "timings": {k: round(v, 3) for k, v in _marks.items()},
    }
    status.update(fields)
    if _status_path is None:
        print(json.dumps(status), file=sys.stderr)
        return
    tmp = _status_path + ".tmp"
    with open(tmp, "w") as f:
        json.dump(status, f, indent=2)
    os.replace(tmp, _status_path)


class FullWrites(io.TextIOBase):
    """A text stream on a file descriptor that writes everything it is given.

    Under gVisor a write to the container's stdout or stderr pipe can return
    after 64 KiB, and Python's unbuffered streams (PYTHONUNBUFFERED) don't
    retry short writes: the rest of a large log record was silently lost.
    This keeps writing until every byte is out (blocking while the pipe is
    full, which is what a pipe should do)."""

    def __init__(self, fd):
        super().__init__()
        self._fd = fd

    def write(self, s):
        view = memoryview(s.encode("utf-8", "backslashreplace"))
        while view:
            n = os.write(self._fd, view)
            view = view[n:]
        return len(s)

    def fileno(self):
        return self._fd

    def writable(self):
        return True


def apply_nproc():
    """Sets RLIMIT_NPROC from NBSANDBOX_NPROC, for this process and the
    kernel it starts. nbsandboxd sets it only inside a sandbox with its own
    kernel; elsewhere the limit would count every process of uid 1000."""
    try:
        n = int(os.environ.get("NBSANDBOX_NPROC", "0"))
    except ValueError:
        return
    if n > 0:
        resource.setrlimit(resource.RLIMIT_NPROC, (n, n))


def _on_sigterm(signum, frame):
    # The service is stopping this run (cancel, timeout or shutdown). Record
    # what we know and exit at once; the output notebook was saved per cell.
    try:
        write_status("terminated")
    finally:
        os._exit(128 + signum)


def _original_cell_index(output_nb_path, cell_index):
    """papermill inserts an 'injected-parameters' cell. Map an index in the
    executed notebook back to the user's notebook (0-based).

    The exception's index counts cells before papermill adds its error cells
    (tagged papermill-error-cell-tag: one at the top, one before the failing
    cell) to the saved output, so those are skipped when locating the
    injected cell."""
    if cell_index is None:
        return None
    try:
        with open(output_nb_path) as f:
            cells = json.load(f).get("cells", [])
        cells = [c for c in cells if "papermill-error-cell-tag" not in c.get("metadata", {}).get("tags", [])]
        for i, cell in enumerate(cells):
            tags = cell.get("metadata", {}).get("tags", [])
            if "injected-parameters" in tags:
                return cell_index - 1 if cell_index > i else cell_index
    except (OSError, ValueError):
        pass
    return cell_index


def script_of(nb):
    """The space path of the Python script a run's notebook wraps
    (metadata.nbsandbox.script, set by nbsandboxd), or None for a notebook."""
    try:
        script = nb.get("metadata", {}).get("nbsandbox", {}).get("script")
    except AttributeError:
        return None
    return script if isinstance(script, str) and script else None


def _read_script(input_nb_path):
    try:
        with open(input_nb_path) as f:
            return script_of(json.load(f))
    except (OSError, ValueError):
        return None


_ANSI = re.compile(r"\x1b\[[0-9;]*[A-Za-z]")
_CELL_LINE = re.compile(r"Cell In\[(\d+)\], line (\d+)")


def script_line(traceback, exec_count):
    """The script's line a failure happened at: the innermost frame in the
    script's cell (IPython names it "Cell In[<execution count>], line N";
    the cell holds the script verbatim, so N is the script's line). None
    when the traceback doesn't say (SystemExit, KeyboardInterrupt...)."""
    text = _ANSI.sub("", "\n".join(traceback or []))
    lines = [int(n) for count, n in _CELL_LINE.findall(text) if exec_count is None or int(count) == exec_count]
    return lines[-1] if lines else None


def script_error(error, script, traceback, failing_cell_tags):
    """A script's failure: no cell index (a script has no cells), the
    script's path, and the line when the script's own code raised."""
    error = dict(error, cell_index=None, script=script, line=None)
    if "nbsandbox-script-source" in failing_cell_tags:
        error["line"] = script_line(traceback, error.get("execution_count"))
    return error


def _cell_tags(nb_path, index):
    try:
        with open(nb_path) as f:
            return _tags(json.load(f)["cells"][index])
    except (OSError, ValueError, KeyError, IndexError, TypeError):
        return []


# Outputs kept in the executed notebook, per run. Past this, outputs still go
# to the live log (which has its own cap) but are no longer stored in the
# notebook: papermill keeps the whole notebook in memory and rewrites it after
# every cell, so endless output would otherwise end in an out-of-memory kill
# and an unbounded output.ipynb.
MAX_STORED_OUTPUT = int(os.environ.get("NBSANDBOX_MAX_STORED_OUTPUT", 5 * 1024 * 1024))


def make_capped_output(orig, limit):
    """Wraps nbclient's NotebookClient.output so stored outputs stop at
    `limit` bytes; returns (wrapper, state)."""
    state = {"bytes": 0, "dropped": 0, "noted": False}

    def output(self, outs, msg, display_id, cell_index):
        before = len(outs)
        out = orig(self, outs, msg, display_id, cell_index)
        if out is None or len(outs) <= before or display_id:
            return out  # nothing stored, or an updatable display (keep its index valid)
        size = len(json.dumps(out, default=str))
        if state["bytes"] + size <= limit:
            state["bytes"] += size
            return out
        outs.pop()
        state["dropped"] += 1
        if not state["noted"]:
            state["noted"] = True
            from nbformat.v4 import new_output  # a NotebookNode, as nbclient expects
            outs.append(new_output("stream", name="stderr",
                                   text=f"[nbsandbox] further output is not stored in this notebook (over {limit // (1024 * 1024)} MiB); see the run log\n"))
        return out  # still returned, so papermill writes it to the log

    return output, state


def append_event(path, event):
    """Appends one JSON line to the run's events file (nbsandboxd reads it
    while the run works). One write, so lines never interleave with the
    notebook's own nbsandbox.emit() calls."""
    line = (json.dumps(event, separators=(",", ":")) + "\n").encode()
    try:
        fd = os.open(path, os.O_WRONLY | os.O_APPEND | os.O_CREAT, 0o600)
        try:
            os.write(fd, line)
        finally:
            os.close(fd)
    except OSError:
        pass  # events are a courtesy; never fail the run over one


def _tags(cell):
    return cell.get("metadata", {}).get("tags", [])


def make_cell_events(orig, events_path):
    """Wraps nbclient's NotebookClient.async_execute_cell to report when each
    code cell starts and finishes, numbered as in the uploaded notebook (the
    cell papermill injects for the parameters is neither reported nor
    counted). A script's run reports no cells."""
    async def execute_cell(self, cell, cell_index, *args, **kwargs):
        mark("kernel_ready")  # the first cell nbclient sends: the kernel is up
        if cell.get("cell_type") != "code" or "injected-parameters" in _tags(cell) or script_of(self.nb):
            # A script has no cells to report.
            return await orig(self, cell, cell_index, *args, **kwargs)
        index = cell_index - sum(1 for c in self.nb.cells[:cell_index] if "injected-parameters" in _tags(c))
        append_event(events_path, {"kind": "cell", "cell_index": index, "state": "started"})
        start, outcome = time.monotonic(), "error"
        try:
            result = await orig(self, cell, cell_index, *args, **kwargs)
            outcome = "ok"
            return result
        finally:
            append_event(events_path, {"kind": "cell", "cell_index": index, "state": "finished", "outcome": outcome,
                                       "duration_seconds": round(time.monotonic() - start, 3)})

    return execute_cell


# Known log noise that is not useful to the notebook's author.
_NOISE = ("Kernel is running over TCP without encryption",)
# A script's parameters cell is empty, so papermill warns about every
# parameter; for a script that is noise too.
_SCRIPT_NOISE = ("Passed unknown parameter: ",)
_quiet = {"script": False}


def _ipc_kernel_manager():
    """A kernel manager that talks to the kernel over Unix sockets instead of
    TCP on loopback. Over TCP, ipykernel prints a "running over TCP without
    encryption" warning straight to stderr (so into every run log), and the
    kernel's ports would be open to every process in the container. The
    sockets go in /tmp, never in the user's space (the working directory)."""
    from jupyter_client.manager import AsyncKernelManager

    class IPCKernelManager(AsyncKernelManager):
        def __init__(self, **kwargs):
            kwargs.setdefault("transport", "ipc")
            kwargs.setdefault("ip", os.path.join(tempfile.mkdtemp(prefix="nbsandbox-kernel-"), "kernel"))
            super().__init__(**kwargs)

    return IPCKernelManager


def _clean_log_record(record):
    """Drop the trailing newline papermill keeps on each output chunk (it
    produced an empty line after every line) and known kernel noise."""
    msg = record.getMessage().rstrip("\n")
    if not msg.strip() or any(n in msg for n in _NOISE) or (_quiet["script"] and msg.startswith(_SCRIPT_NOISE)):
        return False
    record.msg, record.args = msg, None
    return True


KERNEL_STARTUP = os.path.join(os.path.dirname(os.path.abspath(__file__)), "kernel_startup.py")


def install_kernel_startup():
    """Installs kernel_startup.py as an IPython startup file, so it runs in
    the notebook's kernel before the first cell (it bounds the kernel's
    output; see the file). $IPYTHONDIR is in /tmp, empty at every start."""
    if not os.path.exists(KERNEL_STARTUP):
        return
    startup = os.path.join(os.environ.get("IPYTHONDIR", os.path.expanduser("~/.ipython")), "profile_default", "startup")
    os.makedirs(startup, exist_ok=True)
    with open(KERNEL_STARTUP) as src, open(os.path.join(startup, "00-nbsandbox.py"), "w") as dst:
        dst.write(src.read())


FONT_CACHE = "/opt/nbsandbox/matplotlib"


def seed_font_cache(src=FONT_CACHE):
    """Copies matplotlib's font list, built with the image, into
    $MPLCONFIGDIR (in /tmp, empty at every start), so the first chart of a
    run doesn't scan the image's fonts again (seconds). matplotlib rebuilds
    the list itself if it is missing or from another version."""
    dst = os.environ.get("MPLCONFIGDIR")
    if not dst or not os.path.isdir(src):
        return
    try:
        os.makedirs(dst, exist_ok=True)
        for name in os.listdir(src):
            if name.startswith("fontlist-") and name.endswith(".json") and not os.path.exists(os.path.join(dst, name)):
                with open(os.path.join(src, name), "rb") as f, open(os.path.join(dst, name), "wb") as g:
                    g.write(f.read())
    except OSError:
        pass  # only slower


RENDER_TIMEOUT = 300  # seconds

_renderer = {}  # "exporter": a warmed-up HTMLExporter, or "error"
_renderer_ready = threading.Event()


def _warm_renderer():
    """Loads nbconvert and its HTML template, so rendering later takes
    tenths of a second instead of the second a fresh `python -m nbconvert`
    took. Runs in a thread while the kernel starts and the notebook runs
    (the wrapper only waits on the kernel then)."""
    try:
        import nbformat
        from nbconvert import HTMLExporter
        exporter = HTMLExporter()
        exporter.from_notebook_node(nbformat.v4.new_notebook())  # loads the template
        _renderer["exporter"] = exporter
    except Exception as e:  # rendering reports it; the run goes on
        _renderer["error"] = f"{type(e).__name__}: {e}"
    finally:
        _renderer_ready.set()


def start_warming_renderer():
    threading.Thread(target=_warm_renderer, name="warm-renderer", daemon=True).start()


def render_html(output_nb, output_html, timeout=RENDER_TIMEOUT):
    """Renders the executed notebook to HTML, as `jupyter nbconvert --to
    html` does (the same output), with the exporter warmed up in the
    background. In a thread with a time limit: a notebook that makes
    nbconvert hang leaves rendered false, and the run's result stands."""
    if not _renderer_ready.is_set():
        start_warming_renderer()
    deadline = time.monotonic() + timeout
    if not _renderer_ready.wait(timeout):
        return False, f"rendering didn't start within {timeout} s"
    if "exporter" not in _renderer:
        return False, _renderer.get("error", "nbconvert is not available")[-2000:]
    out = {}

    def render():
        try:
            body, _ = _renderer["exporter"].from_filename(output_nb)
            tmp = output_html + ".tmp"
            with open(tmp, "w", encoding="utf-8") as f:
                f.write(body)
            os.replace(tmp, output_html)
            out["ok"] = True
        except Exception as e:
            out["error"] = f"{type(e).__name__}: {e}"

    t = threading.Thread(target=render, name="render", daemon=True)
    t.start()
    t.join(max(deadline - time.monotonic(), 0))
    if t.is_alive():
        return False, f"rendering took longer than {timeout} s"
    if "ok" not in out:
        return False, out.get("error", "rendering failed")[-2000:]
    return True, None


def main(argv):
    global _status_path, _sampler
    _marks.clear()
    _marks["wrapper_started"] = _started
    signal.signal(signal.SIGTERM, _on_sigterm)
    apply_nproc()
    if needs_sampling():
        _sampler = MemorySampler().start()

    space = os.environ.get("NBSANDBOX_SPACE_DIR", "/space")
    run_id = os.environ.get("NBSANDBOX_RUN_ID", "")
    if len(argv) != 2 or not _RUN_ID_RE.match(run_id):
        write_status("wrapper_error", message="usage: nbsandbox_runner.py <notebook>; NBSANDBOX_RUN_ID must be a UUID")
        return EXIT_WRAPPER_ERROR

    run_dir = os.environ.get("NBSANDBOX_RUN_DIR", "/run")
    os.makedirs(os.path.join(run_dir, "artifacts"), exist_ok=True)
    _status_path = os.path.join(run_dir, ".nbsandbox-status.json")
    input_nb = os.path.join(run_dir, "input.ipynb")
    output_nb = os.path.join(run_dir, "output.ipynb")
    output_html = os.path.join(run_dir, "output.html")

    params = {}
    params_path = os.path.join(run_dir, ".nbsandbox-params.json")
    if os.path.exists(params_path):
        try:
            with open(params_path) as f:
                params = json.load(f)
        except (OSError, ValueError) as e:
            write_status("wrapper_error", message=f"cannot read parameters: {e}")
            return EXIT_WRAPPER_ERROR
        if not isinstance(params, dict):
            write_status("wrapper_error", message="parameters must be a JSON object")
            return EXIT_WRAPPER_ERROR

    script = _read_script(input_nb)
    _quiet["script"] = bool(script)

    # papermill logs each line of cell output through the "papermill" logger
    # as the kernel produces it (log_output=True). Plain lines on stderr.
    handler = logging.StreamHandler(sys.stderr)
    handler.setFormatter(logging.Formatter("%(message)s"))
    handler.addFilter(_clean_log_record)
    logging.basicConfig(level=logging.INFO, handlers=[handler])

    install_kernel_startup()
    seed_font_cache()

    import papermill
    from papermill.exceptions import PapermillExecutionError
    try:
        from nbclient.exceptions import DeadKernelError
    except ImportError:  # pragma: no cover
        DeadKernelError = ()

    import nbclient.client
    capped, out_state = make_capped_output(nbclient.client.NotebookClient.output, MAX_STORED_OUTPUT)
    nbclient.client.NotebookClient.output = capped
    cell_events = make_cell_events(nbclient.client.NotebookClient.async_execute_cell,
                                   os.path.join(run_dir, ".nbsandbox-events.jsonl"))
    nbclient.client.NotebookClient.async_execute_cell = cell_events
    # execute_cell (what papermill calls) is a sync wrapper made when the
    # class was defined, around the original: wrap ours the same way.
    from nbclient.util import run_sync
    nbclient.client.NotebookClient.execute_cell = run_sync(cell_events)

    common = {"papermill_version": papermill.__version__}
    mark("imports_done")
    # While the kernel starts and the notebook runs. A run has one CPU, so
    # this delays the kernel's start a little, and saves more at rendering.
    start_warming_renderer()
    state, code, extra = "succeeded", EXIT_OK, {}
    try:
        papermill.execute_notebook(
            input_nb, output_nb,
            parameters=params,
            kernel_name="python3",          # ignore whatever kernel the upload names
            cwd=space,
            log_output=True,
            progress_bar=False,
            request_save_on_cell_execute=True,
            kernel_manager_class=_ipc_kernel_manager(),
        )
    except PapermillExecutionError as e:
        state, code = "execution_error", EXIT_EXEC_ERROR
        extra["error"] = {
            "cell_index": _original_cell_index(output_nb, e.cell_index),
            "execution_count": e.exec_count,
            "ename": e.ename,
            "evalue": str(e.evalue)[:4000],
        }
        if script:
            index = extra["error"]["cell_index"]
            tags = _cell_tags(input_nb, index) if index is not None else []
            extra["error"] = script_error(extra["error"], script, getattr(e, "traceback", None), tags)
    except DeadKernelError as e:
        state, code = "dead_kernel", EXIT_DEAD_KERNEL
        extra["message"] = str(e)[:4000]
    except Exception as e:  # papermill failed outside a cell (bad notebook, kernel start, ...)
        state, code = "wrapper_error", EXIT_WRAPPER_ERROR
        extra["message"] = f"{type(e).__name__}: {e}"[:4000]
    mark("executed")

    rendered, render_error = False, None
    if os.path.exists(output_nb):
        try:
            rendered, render_error = render_html(output_nb, output_html)
        except Exception as e:
            render_error = f"{type(e).__name__}: {e}"
    mark("rendered")
    extra["rendered"] = rendered
    if render_error:
        extra["render_error"] = render_error

    if out_state["dropped"]:
        extra["outputs_not_stored"] = out_state["dropped"]
    write_status(state, **common, **extra)
    return code


if __name__ == "__main__":
    # The run log is this process's stderr: never lose part of a write.
    sys.stdout, sys.stderr = FullWrites(1), FullWrites(2)
    sys.exit(main(sys.argv))
