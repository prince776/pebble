// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

//go:build !dstbugs

// Package dstbugs switches the bugs planted for the deterministic
// simulation tests (DST.md), and candidate fixes for findings. Only a
// build with the dstbugs tag can turn either on: here both are always
// false, and the calls inline away.
package dstbugs

// Bug reports whether the planted bug name is in.
func Bug(name string) bool { return false }

// Fix reports whether the candidate fix name is on.
func Fix(name string) bool { return false }
