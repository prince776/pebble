// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package pebble

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/prince776/go-dst-kit/dsttest"
)

// w1Masks are known base bugs with no fix that W1 doesn't stop on, the way
// memberlist's harness masks N2. Each is masked by name, only when its
// precondition held in the run, and counted with Sometimes, so a mask that
// never fires shows in the coverage report. Remove one once its bug is
// fixed (or has a fix switch).
var w1Masks = []struct {
	name, why string
	match     func(err error, m *w1Model) bool
}{{
	name: "F8b",
	why:  "#5064's second mechanism: an excise's two size estimates reference more of a blob file than it holds",
	match: func(err error, m *w1Model) bool {
		return m.excises > 0 && strings.HasPrefix(err.Error(), "C14: BlobFiles.ReferencedValueSize ")
	},
}}

// w1Masked returns the mask test for a run's checks.
func w1Masked(h *dsttest.Harness, m *w1Model) func(error) bool {
	return func(err error) bool {
		for _, k := range w1Masks {
			if k.match(err, m) {
				h.Sometimes("a known base bug masked: " + k.name)
				return true
			}
		}
		return false
	}
}

// w1Metrics is C14: Pebble's metrics agree with their definitions.
//
//   - BlobFiles.ReferencedValueSize, the values in live blob files that live
//     tables reference, is at most ValueSize, all the values in live blob
//     files (metrics.go defines both; #5064 is the difference gone negative).
//     ReferencedBackingValueSize is left out: its doc calls it an
//     overestimate.
//   - The blob statistics Pebble keeps incrementally equal a recount from
//     the current version: the referenced value size, the sum of the live
//     tables' blob references; the value size, the sum of the live blob
//     files'.
//   - No unsigned field of Metrics is above 2^62: a count or size gone
//     negative wraps around to near 2^64.
//
// masked says whether a failure is a known base bug's (w1Masks); a masked
// one doesn't stop the check.
func w1Metrics(d *DB, masked func(error) bool) error {
	m := d.Metrics()
	if m.BlobFiles.ReferencedValueSize > m.BlobFiles.ValueSize {
		err := errors.Newf("C14: BlobFiles.ReferencedValueSize %d > ValueSize %d", m.BlobFiles.ReferencedValueSize, m.BlobFiles.ValueSize)
		if !masked(err) {
			return err
		}
	}
	if path := wrappedNegative(reflect.ValueOf(*m), "Metrics"); path != "" {
		return errors.Newf("C14: %s, a count or size gone negative", path)
	}
	// The manifest lock as well as DB.mu: an edit applies to the blob
	// statistics, then writes the MANIFEST with DB.mu dropped, and only then
	// installs its version.
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mu.versions.logLock()
	defer d.mu.versions.logUnlock()
	v := d.mu.versions.currentVersion()
	var refs, values uint64
	for l := range v.Levels {
		for t := range v.Levels[l].All() {
			for _, ref := range t.BlobReferences {
				refs += ref.ValueSize
			}
		}
	}
	for f := range v.BlobFiles.All() {
		values += f.Physical.ValueSize
	}
	stats, _ := d.mu.versions.latest.blobFiles.Stats()
	if stats.ReferencedValueSize != refs || stats.ValueSize != values {
		return errors.Newf("C14: blob statistics drifted: referenced value size %d, recounted %d; value size %d, recounted %d",
			stats.ReferencedValueSize, refs, stats.ValueSize, values)
	}
	return nil
}

// wrappedNegative returns the path of an unsigned field of v above 2^62, if
// any.
func wrappedNegative(v reflect.Value, path string) string {
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				if p := wrappedNegative(v.Field(i), path+"."+f.Name); p != "" {
					return p
				}
			}
		}
	case reflect.Array:
		for i := range v.Len() {
			if p := wrappedNegative(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); p != "" {
				return p
			}
		}
	case reflect.Uint64, reflect.Uint:
		if v.Uint() > 1<<62 {
			return fmt.Sprintf("%s = %d", path, v.Uint())
		}
	case reflect.Int64, reflect.Int:
		if v.Int() < 0 && v.Type() != reflect.TypeOf(time.Duration(0)) {
			return fmt.Sprintf("%s = %d", path, v.Int())
		}
	}
	return ""
}
