// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// Reads a zip archive in memory (an .xlsx or .pptx is one), for previews:
// the central directory, then one entry at a time, inflated with the
// browser's own DecompressionStream. No ZIP64, no encryption: what Office
// and the Python libraries write. Every inflated entry is capped, so a small
// file that inflates to gigabytes (a zip bomb) stops at the cap.

const EOCD = 0x06054b50;
const CENTRAL = 0x02014b50;
const LOCAL = 0x04034b50;

export class ZipError extends Error {}

/** The entries of a zip: Map name -> {method, size, compressed, offset}. */
export function zipEntries(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  // The end-of-central-directory record: in the last 22 bytes, or up to
  // 64 KB earlier when the archive has a comment.
  let end = -1;
  for (let i = bytes.length - 22; i >= Math.max(0, bytes.length - 22 - 65535); i--) {
    if (view.getUint32(i, true) === EOCD) {
      end = i;
      break;
    }
  }
  if (end < 0) throw new ZipError("not a zip archive");
  const count = view.getUint16(end + 10, true);
  let p = view.getUint32(end + 16, true);
  const names = new TextDecoder();
  const entries = new Map();
  for (let n = 0; n < count; n++) {
    if (p + 46 > bytes.length || view.getUint32(p, true) !== CENTRAL) throw new ZipError("damaged zip archive");
    const method = view.getUint16(p + 10, true);
    const compressed = view.getUint32(p + 20, true);
    const size = view.getUint32(p + 24, true);
    const nameLen = view.getUint16(p + 28, true);
    const extraLen = view.getUint16(p + 30, true);
    const commentLen = view.getUint16(p + 32, true);
    const offset = view.getUint32(p + 42, true);
    if (compressed === 0xffffffff || size === 0xffffffff || offset === 0xffffffff) throw new ZipError("ZIP64 archives aren't previewed");
    const name = names.decode(bytes.subarray(p + 46, p + 46 + nameLen));
    entries.set(name, { method, size, compressed, offset });
    p += 46 + nameLen + extraLen + commentLen;
  }
  return entries;
}

/**
 * An entry's bytes, at most max of them: {bytes, truncated}. Stored and
 * deflated entries only.
 */
export async function zipRead(bytes, entry, max) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const p = entry.offset;
  if (p + 30 > bytes.length || view.getUint32(p, true) !== LOCAL) throw new ZipError("damaged zip archive");
  const start = p + 30 + view.getUint16(p + 26, true) + view.getUint16(p + 28, true);
  const data = bytes.subarray(start, start + entry.compressed);
  if (entry.method === 0) return { bytes: data.subarray(0, max), truncated: data.length > max };
  if (entry.method !== 8) throw new ZipError(`compression method ${entry.method} isn't supported`);
  const reader = new Blob([data]).stream().pipeThrough(new DecompressionStream("deflate-raw")).getReader();
  const chunks = [];
  let total = 0;
  let truncated = false;
  for (;;) {
    let r;
    try {
      r = await reader.read();
    } catch {
      throw new ZipError("damaged zip archive");
    }
    if (r.done) break;
    chunks.push(r.value);
    total += r.value.length;
    if (total >= max) {
      truncated = total > max || !(await reader.read().then((x) => x.done, () => true));
      reader.cancel().catch(() => {});
      break;
    }
  }
  const out = new Uint8Array(Math.min(total, max));
  let o = 0;
  for (const c of chunks) {
    const part = c.subarray(0, out.length - o);
    out.set(part, o);
    o += part.length;
    if (o >= out.length) break;
  }
  return { bytes: out, truncated };
}

/** An entry as text (UTF-8), at most max bytes of it: {text, truncated}, or null if missing. */
export async function zipText(bytes, entries, name, max) {
  const entry = entries.get(name);
  if (!entry) return null;
  const r = await zipRead(bytes, entry, max);
  return { text: new TextDecoder().decode(r.bytes), truncated: r.truncated };
}
