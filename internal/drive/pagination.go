package drive

import (
	"context"

	"github.com/ppxb/miyabi/internal/pan"
)

// WalkFilePages traverses all pages of a storage directory. A visitor returns false
// when its search is complete. Each page is validated before visiting so incomplete
// listings cannot commit a scan or authorize removing offline history.
func WalkFilePages(ctx context.Context, fetch func(offset int) (pan.FilePage, error), visit func(pan.FilePage) (bool, error)) error {
	total, offset, received := -1, 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := fetch(offset)
		if err != nil {
			return err
		}
		if total == -1 {
			total = page.Total
		}
		received += len(page.Files)
		hasMore := received < total
		next := page.NextOffset
		if next == 0 {
			next = offset + len(page.Files)
		}
		if page.Total != total || total < 0 || received > total ||
			page.HasMore != nil && *page.HasMore != hasMore ||
			hasMore && (len(page.Files) == 0 || next <= offset) {
			return ErrDirectoryIncomplete
		}
		page.HasMore = &hasMore
		more, err := visit(page)
		if err != nil {
			return err
		}
		if !more || !hasMore {
			return nil
		}
		offset = next
	}
}

// WalkOfflinePages traverses pages of offline tasks until exhausted or visitor returns false.
func WalkOfflinePages(ctx context.Context, fetch func(page int) (pan.OfflinePage, error), visit func(pan.OfflinePage) (bool, error)) error {
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		remote, err := fetch(page)
		if err != nil {
			return err
		}
		more, err := visit(remote)
		if err != nil {
			return err
		}
		if !more || page >= remote.PageCount {
			return nil
		}
	}
}
