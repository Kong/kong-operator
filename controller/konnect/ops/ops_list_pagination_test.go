package ops

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNextPageCursorStopsAfterMaxListPages(t *testing.T) {
	seenCursors := map[string]struct{}{}
	// The first page is requested without a cursor: maxListPages-1 cursors
	// request pages 2 to maxListPages, which are allowed.
	for i := range maxListPages - 1 {
		cursor, err := nextPageCursor(new(fmt.Sprintf("cursor-%d", i)), seenCursors)
		require.NoError(t, err, "cursor %d", i)
		require.NotNil(t, cursor)
	}
	// One more cursor would request page maxListPages+1.
	cursor, err := nextPageCursor(new("cursor-beyond"), seenCursors)
	require.ErrorIs(t, err, errTooManyListPages)
	assert.Nil(t, cursor)

	// The last page needs no further cursor.
	cursor, err = nextPageCursor(nil, seenCursors)
	require.NoError(t, err)
	assert.Nil(t, cursor)
}

func TestPageAfterCursorFromNextPageURL(t *testing.T) {
	tests := []struct {
		name      string
		next      string
		expected  string
		expectErr bool
	}{
		{
			name:     "next-page URI carrying a page[after] cursor",
			next:     "/v2/control-planes/cpg-12345/group-memberships?page%5Bafter%5D=cursor-1",
			expected: "cursor-1",
		},
		{
			name:     "bare cursor",
			next:     "cursor-1",
			expected: "cursor-1",
		},
		{
			name:      "next-page URI without a page[after] cursor",
			next:      "/v2/control-planes/cpg-12345/group-memberships?page%5Bsize%5D=10",
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := pageAfterCursorFromNextPageURL(tt.next)
			if tt.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got)
		})
	}
}
