[Docs](../README.md) › [Use](README.md) › Behind an agent app

# Behind an agent app

An app whose users hold conversations (a chat frontend with an agent behind it) should give **each conversation its own space**, set an expiry on it, and delete it when the conversation ends.

One space per end user is the wrong pattern. It fills with every conversation's files, and an agent working on today's question sees files from unrelated old ones. A space per conversation starts empty, holds only what that conversation made, and goes away with it.

## Step by step

1. **When a conversation starts, create its space with an expiry.** Keep the space's ID with the conversation in your app.

   ```bash
   curl -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" -H 'Content-Type: application/json' \
     -d '{"name": "conversation 81f3", "expires_after": "72h"}' "$NBSANDBOX_URL/v1/spaces"
   # → {"id":"6f1c…","expires_after":"72h","expires_at":"…",…}
   ```

   Over MCP, the agent can do it itself: `create_space` with `expires_after` ([../reference/mcp.md](../reference/mcp.md)). If the operator sets `spaces.default_expiry`, every new space expires without asking.

2. **The agent works in that space** over MCP or the API: it writes notebooks and data, runs them, opens sessions. Give the agent only that space's ID.

3. **When the conversation is closed, delete the space:** `DELETE /v1/spaces/{id}`, or the MCP tool `delete_space`. Deleting is the normal end. It is refused (`409`) while a run is queued or running: cancel the run, or try again when it ends.

4. **Expiry catches the rest.** A conversation the user just leaves is never closed. Its space is deleted once it has gone unused for `expires_after`.

## What keeps a space alive

Each of these moves the expiry to now + `expires_after`: a run or function call starting or ending, a session opening or ending, a file change, a publish. Reading files does not. So a space lives as long as the agent keeps working in it, plus `expires_after`.

A space is never deleted while a run is queued or running, or a session is open in it. It waits for the next check after they end.

A space with a **schedule that is on** or a **published function** never expires. Something outside the conversation may rely on them. Pause or delete the schedules and delete the functions if the space should still expire. The details are in [spaces-and-files.md](spaces-and-files.md#expiry).

## Sizing

- **Spaces per owner:** the spaces your app creates count toward its caller ID's `quotas.max_spaces` (no limit by default). Set it, or a per-owner override (`quotas.owners`), to at least the number of conversations open at once plus those not yet expired.
- **Space quota:** each space holds up to `uploads.max_space` (500 MiB by default), run outputs included. That is per conversation, not per user.
- **The expiry:** short enough that abandoned spaces don't pile up, long enough that a user coming back to a conversation still finds its files. A day to a few days suits most chat apps.

---

Using nbsandbox: [Spaces and files](spaces-and-files.md) · [Runs](runs.md) · [Sharing a space](sharing.md) · **Behind an agent app**
