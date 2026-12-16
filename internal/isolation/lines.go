// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package isolation

import "bytes"

// CappedLines is a bufio.SplitFunc like bufio.ScanLines that never fails on
// a long line: a line longer than max comes out in pieces of max bytes. A
// fetcher's output is followed for its write records after it serves, and a
// scanner that stopped at the first over-long line would drop every record
// after it (a notebook can make the fetcher log a long line, an HTTP path).
// A piece of a long line is never a valid record: records are short, and
// signed with a key the notebook doesn't have.
func CappedLines(max int) func(data []byte, atEOF bool) (int, []byte, error) {
	return func(data []byte, atEOF bool) (int, []byte, error) {
		if atEOF && len(data) == 0 {
			return 0, nil, nil
		}
		if i := bytes.IndexByte(data, '\n'); i >= 0 && i <= max {
			return i + 1, bytes.TrimSuffix(data[:i], []byte("\r")), nil
		}
		if len(data) >= max {
			return max, data[:max], nil
		}
		if atEOF {
			return len(data), data, nil
		}
		return 0, nil, nil
	}
}
