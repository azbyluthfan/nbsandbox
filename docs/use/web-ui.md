[Docs](../README.md) › [Use](README.md) › The web UI

# The web UI

What it can do:
- **Browse and manage files:** a folder tree with upload (button, or drag and drop onto a folder), new file, new folder, rename or move, and delete (a folder asks first and says how many files it holds).
- **Edit:** notebooks cell by cell (add, move, delete, code or markdown, the `parameters` tag, the contract) and text files, with syntax highlighting. Python syntax errors are underlined as you type, and imports the runner image doesn't have get a warning. Typing `pd.` (after `import pandas as pd` in any cell) lists what the runner image's pandas offers, with signatures and docs; `Ctrl+Space` opens the list anywhere, and hovering a library name shows its docs. Without a session, completion knows modules and the names your cells define, not the types of your variables; with one, it knows the real objects. You edit the version you opened: if someone saves the file meanwhile you see a notice, and saving asks whether to reload, save a copy, or overwrite.
- **Work interactively:** start a notebook's session and run its cells one by one, keeping the variables (Shift-Enter, as in Jupyter). Outputs, tables and charts appear under the cells, and completion comes from the live kernel: `df.` lists the DataFrame's columns. **Variables** lists what the kernel holds (type, shape, a DataFrame's columns), and **Interrupt** stops a running cell. See [sessions.md](sessions.md).
- **Run and publish:** run a notebook (optionally read-only) and follow the live log; publish it as a function and call it from a form built from its input schema. A Python script's page (`.py`) has the same Run and Publish, its publish dialog taking the contract as JSON ([runs.md](runs.md#python-scripts)).
- **Share a space:** a space's **Members** section lists who has which role; owners grant `read`, `write` or `owner` by caller ID, and each member chooses their own connections for the space's names ([sharing.md](sharing.md)). What your role doesn't allow isn't offered.
- **See the workers:** **Compute** lists the workers that run notebooks and sessions, what each runs on, and how many runs and sessions each holds of what it can take. A run's page names its worker and charts its memory (against its limit), CPU and disk writes, live while it runs and kept afterwards; **Compute** shows what each worker's runs and sessions use now. Administrators also see whose runs and sessions are on each worker.


A deployment that turns it on serves it at its own address: you sign in with your organisation's account (or a nbsandbox username and password) and see your own spaces and those shared with you, the same ones the API and your applications use. **Sign out** is at the top right. On a developer's machine (`make up`) it runs without sign-in at `http://127.0.0.1:8090`, where you pick a user. [start/tour.md](../start/tour.md) shows each screen.

---

Using nbsandbox: [Spaces and files](spaces-and-files.md) · [Runs](runs.md) · [Results and live logs](results.md) · **The web UI**
