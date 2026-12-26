package handlers

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/imagesize"
)

// LibraryFolderView is one page of a library folder as one viewer sees it.
type LibraryFolderView struct {
	Entries []catalog.LibraryFolderEntry
	Next    *catalog.LibraryFolderPosition
	// Cards holds the entries' titles and the titles whose posters stand for
	// the folders, Extras the entries' extras, both by content ID. One that
	// vanished since the entries were read is missing.
	Cards  map[string]CollectionItemView
	Extras map[string]catalog.ItemExtraInfo
	// Pictures holds the URLs of the folders' own pictures by stored path.
	Pictures map[string]string
}

// SetFolderRepository sets the repository LibraryFolder reads.
func (h *CatalogHandler) SetFolderRepository(repo *catalog.FolderRepository) {
	h.folders = repo
}

// LibraryFolder returns up to limit (at most 100) entries of
// one folder of a library. A library the viewer cannot open or that has folder
// browsing off, and a folder that is missing or holds nothing the viewer may
// see, are the same 404.
func (h *CatalogHandler) LibraryFolder(ctx context.Context, v ItemViewer, libraryID int, folder string, after *catalog.LibraryFolderPosition, limit int) (LibraryFolderView, error) {
	var view LibraryFolderView
	library, err := h.folders.GetByID(ctx, libraryID)
	if err == nil && (!library.Enabled || !library.FoldersEnabled) {
		err = catalog.ErrFolderNotFound
	}
	if err == nil {
		view.Entries, view.Next, err = h.folders.ListLibraryFolder(ctx, libraryID, folder, v.Access, after, limit)
	}
	if errors.Is(err, catalog.ErrFolderNotFound) || errors.Is(err, catalog.ErrLibraryFolderNotFound) {
		return LibraryFolderView{}, apiError(http.StatusNotFound, "not_found", "Folder not found")
	}
	if err != nil {
		return LibraryFolderView{}, apiError(http.StatusInternalServerError, "internal_error", "Failed to list the folder").WithCause(err)
	}
	var titles, extras, pictures []string
	for _, e := range view.Entries {
		switch e.Kind {
		case catalog.LibraryFolderEntryFolder, catalog.LibraryFolderEntryTitle:
			titles = append(titles, e.ContentID)
			pictures = append(pictures, e.PicturePath)
		case catalog.LibraryFolderEntryExtra:
			extras = append(extras, e.ContentID)
		}
	}
	view.Pictures = h.itemsH.detailSvc.PresignImageURLs(ctx, pictures, "poster", string(v.Access.ImageSizeFor(imagesize.SlotPoster)))
	// Several folders can show the same title's poster.
	slices.Sort(titles)
	titles = slices.Compact(titles)
	if len(titles) > 0 {
		items, err := h.itemsH.itemRepo.GetSearchItemsByIDsWithAccess(ctx, titles, v.Access)
		if err != nil {
			return LibraryFolderView{}, apiError(http.StatusInternalServerError, "internal_error", "Failed to list the folder").WithCause(err)
		}
		view.Cards = make(map[string]CollectionItemView, len(items))
		for _, card := range h.catalogItemResponses(ctx, v, items, "", []int{libraryID}, v.Access) {
			view.Cards[card.ContentID] = card
		}
	}
	if view.Extras, err = h.itemsH.detailSvc.ExtrasByID(ctx, extras, v.Access); err != nil {
		return LibraryFolderView{}, apiError(http.StatusInternalServerError, "internal_error", "Failed to list the folder").WithCause(err)
	}
	return view, nil
}
