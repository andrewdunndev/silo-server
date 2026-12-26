package scanner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/Silo-Server/silo-server/internal/models"
	"github.com/Silo-Server/silo-server/internal/pathscope"
)

// folderPictureCacher stores a library folder's own picture in the image cache.
type folderPictureCacher interface {
	CacheFolderPicture(ctx context.Context, data []byte) (storedPath string, thumbhash string, err error)
}

// folderPictureNames name a folder's own picture, without extension, in
// precedence order: the names of a title's folder poster (internal/metadata/nfo
// images.go).
var folderPictureNames = []string{"poster", "folder", "cover", "default"}

// syncFolderPictures brings the stored pictures of a library's folders in line
// with the listings a scan read, when the library is browsed by folder. scope is
// the scanned subtree, or "" for a full scan. A picture that did not change is
// not read again. Problems are logged and tried again by the next scan; they
// never fail this one.
func (s *Scanner) syncFolderPictures(ctx context.Context, folder *models.MediaFolder, scope string, result *ScanResult) {
	if s.imageCacher == nil || !folder.FoldersEnabled {
		return
	}
	roots := compactScanRoots(cleanScanRoots(folder.Paths))
	scopes := []string{scope}
	if scope == "" {
		scopes = roots
	}
	// When no root could be read, the library may be on the move.
	if scope == "" && len(result.Sidecars) > 0 {
		if err := s.deleteFolderPicturesOutsideRoots(ctx, folder.ID, roots, folder.Paths); err != nil {
			slog.WarnContext(ctx, "scanner: deleting pictures of removed library paths failed", "component", "scanner", "folder_id", folder.ID, "error", err)
		}
	}
	stored, err := s.folderPictureSources(ctx, folder.ID, scopes)
	if err != nil {
		slog.WarnContext(ctx, "scanner: reading folder pictures failed", "component", "scanner", "folder_id", folder.ID, "error", err)
		return
	}
	dirs := newSidecarDirs(result.Sidecars)
	slots := make(chan struct{}, max(1, s.workerCount()))
	var wg sync.WaitGroup
	for dir := range result.Sidecars {
		// A root's name and picture are never shown.
		if slices.Contains(roots, dir) || ctx.Err() != nil {
			continue
		}
		path, info, ok := dirs.findNamed(dir, folderPictureNames)
		if ok && path == "" {
			continue // a stored picture is gone
		}
		current := stored[dir]
		delete(stored, dir)
		if !ok {
			slog.WarnContext(ctx, "scanner: reading folder picture failed", "component", "scanner", "path", dir)
		} else if source := extraStillSource(path, info); source != current {
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				s.storeFolderPicture(ctx, folder.ID, dir, path, source, info)
			})
		}
	}
	wg.Wait()
	// What is left has no picture, or was not walked.
	var gone []string
	for dir := range stored {
		if !pathWithinAnyRoot(dir, result.unverifiedPaths) {
			gone = append(gone, dir)
		}
	}
	if len(gone) == 0 || ctx.Err() != nil {
		return
	}
	if _, err := s.fileRepo.Pool().Exec(ctx, `DELETE FROM library_folder_pictures WHERE media_folder_id = $1 AND folder_path = ANY($2)`, folder.ID, gone); err != nil {
		slog.WarnContext(ctx, "scanner: deleting folder pictures failed", "component", "scanner", "folder_id", folder.ID, "error", err)
	}
}

// storeFolderPicture copies the picture at path, which find inspected as info,
// for the folder dir. One that cannot be decoded is recorded without a copy, so
// it is read again only once it changes.
func (s *Scanner) storeFolderPicture(ctx context.Context, folderID int, dir, path, source string, info fs.FileInfo) {
	stored, thumbhash, err := cacheSidecarImage(path, info, func(data []byte) (string, string, error) {
		return s.imageCacher.CacheFolderPicture(ctx, data)
	})
	if err != nil {
		slog.WarnContext(ctx, "scanner: storing folder picture failed", "component", "scanner", "path", path, "error", err)
		if !errors.Is(err, errUndecodableImage) {
			return
		}
		stored, thumbhash = "", ""
	}
	if _, err := s.fileRepo.Pool().Exec(ctx, `
		INSERT INTO library_folder_pictures (media_folder_id, folder_path, picture_path, picture_source, picture_thumbhash)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (media_folder_id, folder_path) DO UPDATE SET
			picture_path = EXCLUDED.picture_path, picture_source = EXCLUDED.picture_source, picture_thumbhash = EXCLUDED.picture_thumbhash`,
		folderID, dir, stored, source, thumbhash); err != nil {
		slog.WarnContext(ctx, "scanner: saving folder picture failed", "component", "scanner", "path", path, "error", err)
	}
}

// folderPictureSources returns the picture_source of each stored folder at or
// under one of scopes.
func (s *Scanner) folderPictureSources(ctx context.Context, folderID int, scopes []string) (map[string]string, error) {
	clauses, args := pathscope.CoverageClauses("folder_path", scopes, 2)
	rows, err := s.fileRepo.Pool().Query(ctx, `SELECT folder_path, picture_source FROM library_folder_pictures
		WHERE media_folder_id = $1 AND (`+strings.Join(clauses, " OR ")+`)`, append([]any{folderID}, args...)...)
	if err != nil {
		return nil, err
	}
	sources := make(map[string]string)
	var dir, source string
	if _, err := pgx.ForEachRow(rows, []any{&dir, &source}, func() error {
		sources[dir] = source
		return nil
	}); err != nil {
		return nil, err
	}
	return sources, rows.Err()
}

// deleteFolderPicturesOutsideRoots deletes the pictures of folders outside every
// one of roots, unless the library's paths changed since the scan loaded them
// (loadedPathsCurrentSQL).
func (s *Scanner) deleteFolderPicturesOutsideRoots(ctx context.Context, folderID int, roots, loadedPaths []string) error {
	if len(roots) == 0 {
		return fmt.Errorf("folder %d has no configured roots", folderID)
	}
	clauses, args := pathscope.CoverageClauses("folder_path", roots, 3)
	_, err := s.fileRepo.Pool().Exec(ctx, `DELETE FROM library_folder_pictures WHERE media_folder_id = $1 AND `+loadedPathsCurrentSQL+`
		AND NOT (`+strings.Join(clauses, " OR ")+`)`, append([]any{folderID, loadedPathsArg(loadedPaths)}, args...)...)
	return err
}
