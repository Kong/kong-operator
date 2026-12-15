package ops

import (
	"fmt"
	"net/url"
	"strings"
)

// listPageSize is the page size requested when listing Konnect entities page
// by page. This maintenance branch has no --konnect-list-page-size flag, so it
// uses Konnect's default, which is also the largest page size Konnect accepts.
const listPageSize int64 = 100

// maxListPages is the most pages a listing requests. A list that still has a
// next page after it is reported as an error rather than requested forever.
const maxListPages = 1000

// errTooManyListPages is returned when a listing has more than maxListPages
// pages.
var errTooManyListPages = fmt.Errorf("listing has more than %d pages", maxListPages)

// nextPageCursor returns the page[after] cursor of the page following the one
// whose meta.page.next is next, or nil when that page was the last one.
// seenCursors holds the cursors already requested: a cursor seen again is
// reported as an error, as following it would never end the listing, as is a
// next page beyond maxListPages pages.
func nextPageCursor(next *string, seenCursors map[string]struct{}) (*string, error) {
	if next == nil || *next == "" {
		return nil, nil
	}
	cursor, err := pageAfterCursorFromNextPageURL(*next)
	if err != nil {
		return nil, err
	}
	if _, ok := seenCursors[cursor]; ok {
		return nil, fmt.Errorf("next page cursor %q repeated", cursor)
	}
	// The first page is requested without a cursor: len(seenCursors)+1 pages
	// have been requested.
	if len(seenCursors)+1 >= maxListPages {
		return nil, errTooManyListPages
	}
	seenCursors[cursor] = struct{}{}
	return &cursor, nil
}

// pageAfterCursorFromNextPageURL extracts the page[after] item cursor from a
// Konnect list response's meta.page.next. Depending on the API, it is either a
// next-page URI, from which the cursor is parsed, as the list requests'
// PageAfter parameter expects only the cursor, or the bare cursor itself,
// which is returned as is.
func pageAfterCursorFromNextPageURL(next string) (string, error) {
	if !strings.Contains(next, "?") && !strings.Contains(next, "://") {
		return next, nil
	}
	u, err := url.Parse(next)
	if err != nil {
		return "", fmt.Errorf("failed to parse next page URI %q: %w", next, err)
	}
	cursor := u.Query().Get("page[after]")
	if cursor == "" {
		return "", fmt.Errorf("next page URI %q carries no page[after] cursor", next)
	}
	return cursor, nil
}
