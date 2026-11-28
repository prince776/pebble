// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

//go:build dstbugs

// Package dstbugs switches the bugs planted for the deterministic
// simulation tests (DST.md), and candidate fixes for findings.
package dstbugs

import (
	"os"
	"slices"
	"strings"
)

// Bug reports whether the planted bug name is in: named in $DSTBUG
// (comma-separated). It reads the environment on each call, so a test can
// set it (t.Setenv) before a sweep.
func Bug(name string) bool { return slices.Contains(strings.Split(os.Getenv("DSTBUG"), ","), name) }

// Fix reports whether the candidate fix name is on: named in $DSTFIX.
func Fix(name string) bool { return slices.Contains(strings.Split(os.Getenv("DSTFIX"), ","), name) }
