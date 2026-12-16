// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package isolation

import (
	"bufio"
	"strings"
	"testing"
)

// A line longer than the cap doesn't stop the scanner: the records after it
// still come through.
func TestCappedLinesKeepsGoing(t *testing.T) {
	long := strings.Repeat("x", 100)
	in := "fetcher: serving\n" + long + "\r\n" + FetcherRecordPrefix + "a\nlast"
	sc := bufio.NewScanner(strings.NewReader(in))
	sc.Buffer(make([]byte, 0, 16), 32)
	sc.Split(CappedLines(32))
	var got []string
	for sc.Scan() {
		got = append(got, sc.Text())
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) < 4 || got[0] != "fetcher: serving" || got[len(got)-2] != FetcherRecordPrefix+"a" || got[len(got)-1] != "last" {
		t.Fatalf("%q", got)
	}
	for _, l := range got {
		if len(l) > 32 {
			t.Fatalf("a piece longer than the cap: %d", len(l))
		}
	}
}
