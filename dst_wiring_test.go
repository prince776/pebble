// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/vfs"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

var worldPtrType = reflect.TypeOf((*dst.World)(nil))

// worldsNot walks v's object graph (pointers, structs, interfaces,
// slices, arrays, maps) and returns the paths of *dst.World fields that
// are not w: nil ones fall back to the real World.
func worldsNot(v reflect.Value, w *dst.World) []string {
	seen := map[uintptr]bool{}
	var bad []string
	var walk func(v reflect.Value, path string, depth int)
	walk = func(v reflect.Value, path string, depth int) {
		if depth > 40 || !v.IsValid() {
			return
		}
		if v.Type() == worldPtrType {
			if v.Pointer() != reflect.ValueOf(w).Pointer() {
				bad = append(bad, path)
			}
			return
		}
		if strings.HasPrefix(v.Type().PkgPath(), "github.com/prince776/go-dst-kit") {
			return // the World's own machinery
		}
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			walk(v.Elem(), path, depth+1)
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem(), path, depth+1)
			}
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i), path+"."+v.Type().Field(i).Name, depth+1)
			}
		case reflect.Slice, reflect.Array:
			if v.Kind() == reflect.Slice && v.IsNil() {
				return
			}
			if k := v.Type().Elem().Kind(); k != reflect.Pointer && k != reflect.Struct && k != reflect.Interface && k != reflect.Array && k != reflect.Slice {
				return // bytes, numbers
			}
			for i := 0; i < v.Len() && i < 64; i++ {
				walk(v.Index(i), fmt.Sprintf("%s[%d]", path, i), depth+1)
			}
		case reflect.Map:
			it := v.MapRange()
			for n := 0; it.Next() && n < 64; n++ {
				walk(it.Value(), path+"[…]", depth+1)
			}
		}
	}
	walk(v, "d", 0)
	return bad
}

// Every *dst.World a simulated DB holds, anywhere in its object graph
// after it has written, flushed and compacted, is the DB's own World: a
// nil one would run that part of Pebble on the real World, which the
// simulation notices only if something there waits.
// The negative case: a DB opened on the real World has none that is the
// simulated World.
func TestDSTWorldWiring(t *testing.T) {
	var bad []string
	res := dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("db", func(w *dst.World) {
			d, err := Open("db", &Options{World: w, FS: vfs.NewDSTFS(w.FS())})
			if err != nil {
				h.Failf("open: %v", err)
				return
			}
			for i := 0; i < 100; i++ {
				if err := d.Set([]byte(fmt.Sprintf("k%03d", i)), []byte("v"), Sync); err != nil {
					h.Failf("set: %v", err)
					return
				}
			}
			if err := d.Flush(); err != nil {
				h.Failf("flush: %v", err)
				return
			}
			if err := d.Compact(context.Background(), []byte("a"), []byte("z"), false); err != nil {
				h.Failf("compact: %v", err)
				return
			}
			bad = worldsNot(reflect.ValueOf(d), w)
			if err := d.Close(); err != nil {
				h.Failf("close: %v", err)
			}
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("%d World fields aren't the DB's World:\n  %s", len(bad), strings.Join(bad, "\n  "))
	}

	// Negative case: the walk does find Worlds that differ.
	d, err := Open("", &Options{FS: vfs.NewMem()})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	sim := dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		h.Machine("x", func(w *dst.World) {
			if len(worldsNot(reflect.ValueOf(d), w)) == 0 {
				h.Failf("the walk found no World on a real DB")
			}
		})
	}, nil)
	if sim.Err != nil {
		t.Fatal(sim.Err)
	}
}
