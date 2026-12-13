package database

import (
	"context"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/predicate"
)

// LibraryFiles scopes file rows to the account and root directory of a mounted source.
func LibraryFiles(source domain.LibrarySource) predicate.File {
	return file.And(file.AccountIDEQ(source.AccountID), file.RootIDEQ(source.Directory.ID))
}

// ReferencedFile also accepts old links, but never chooses an arbitrary account
// when the provider ID matches more than one row in the caller's scope.
func ReferencedFile(ctx context.Context, query *ent.FileSelect, ref string) (*ent.File, error) {
	accountID, fileID := domain.ParseFileReference(ref)
	if accountID != "" {
		query.Where(file.AccountIDEQ(accountID))
	}
	record, err := query.Where(file.FileIDEQ(fileID)).Only(ctx)
	if ent.IsNotSingular(err) {
		return nil, domain.E(domain.KindConflict, "多个账号存在相同文件 ID，请从媒体库重新播放或重新导出 STRM", err)
	}
	return record, err
}
