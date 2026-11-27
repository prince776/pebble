// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// A DB opens, writes, flushes, closes and reopens inside a simulated World
// (no faults): the migration runs.
func TestDSTSmoke(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 10}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) {
			opts := &Options{World: w, FS: vfs.NewDSTFS(w.FS())}
			d, err := Open("db", opts)
			if err != nil {
				h.Failf("open: %v", err)
				return
			}
			for i := 0; i < 200; i++ {
				if err := d.Set([]byte(fmt.Sprintf("k%04d", i)), []byte(fmt.Sprintf("v%d", i)), Sync); err != nil {
					h.Failf("set: %v", err)
					return
				}
			}
			if err := d.Flush(); err != nil {
				h.Failf("flush: %v", err)
				return
			}
			if err := d.Close(); err != nil {
				h.Failf("close: %v", err)
				return
			}
			d, err = Open("db", &Options{World: w, FS: vfs.NewDSTFS(w.FS())})
			if err != nil {
				h.Failf("reopen: %v", err)
				return
			}
			defer d.Close()
			for i := 0; i < 200; i++ {
				v, c, err := d.Get([]byte(fmt.Sprintf("k%04d", i)))
				if err != nil {
					h.Failf("get k%04d: %v", i, err)
					return
				}
				if !bytes.Equal(v, []byte(fmt.Sprintf("v%d", i))) {
					h.Failf("k%04d = %q", i, v)
				}
				c.Close()
			}
			h.Sometimes("reopened and read")
		})
		h.Expect("reopened and read")
		if os.Getenv("DST_DUMP") != "" {
			h.Final("dump", func(w *dst.World) error {
				buf := make([]byte, 1<<22)
				os.Stderr.Write(buf[:runtime.Stack(buf, true)])
				return nil
			})
		}
	})
}
