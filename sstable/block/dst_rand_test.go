// Copyright 2026 The LevelDB-Go and Pebble Authors. All rights reserved. Use
// of this source code is governed by a BSD-style license that can be found in
// the LICENSE file.

package block

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// InitWithRand draws one sampling seed per adaptive setting from seed, and
// none for a profile without one.
func TestDSTInitWithRand(t *testing.T) {
	for _, tc := range []struct {
		profile *CompressionProfile
		draws   int
	}{
		{SnappyCompression, 0},
		{FastCompression, 1},
		{BalancedCompression, 2},
	} {
		n := 0
		var p PhysicalBlockMaker
		p.InitWithRand(tc.profile, ChecksumTypeCRC32c, nil, func() uint64 { n++; return uint64(n) })
		p.Close()
		require.Equal(t, tc.draws, n, tc.profile.Name)
	}
}
