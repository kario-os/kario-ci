package main

import (
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// pager reads one kind of the media library through media.list@2, page by
// page in the library's order (one answer of version 1 could pass the
// longest message an app reads). A total that changes between pages (a
// file added or deleted meanwhile) moves what the next offset holds: the
// read starts again from the first page, once. Should it change again,
// the read goes on, leaving out what it already has: it ends, with
// nothing twice, at worst short of an item until the next load.
type pager struct {
	app   *sdk.App
	kind  string
	items []ui.MediaItem
	seen  map[string]bool
	// next is the offset of the page to read; total the library's size as
	// the pages read say.
	next, total     int
	restarted, done bool
}

// more reads the next page, then runs then with the call's error; done is
// set after the last page or an error.
func (pg *pager) more(then func(error)) {
	var page ui.MediaPage
	pg.app.Go(ui.CapMediaList2, ui.MediaListArgs{Kind: pg.kind, Offset: pg.next, Limit: ui.MediaPageMax}, &page, func(err error) {
		switch {
		case err != nil:
			pg.done = true
		case pg.next > 0 && page.Total != pg.total && !pg.restarted:
			pg.items, pg.seen, pg.next, pg.restarted = nil, nil, 0, true
		default:
			if pg.seen == nil {
				pg.seen = map[string]bool{}
			}
			for _, it := range page.Items {
				if !pg.seen[it.ID] {
					pg.seen[it.ID] = true
					pg.items = append(pg.items, it)
				}
			}
			pg.total = page.Total
			pg.done = page.Next <= pg.next || len(pg.items) >= page.Total
			pg.next = page.Next
		}
		then(err)
	})
}
