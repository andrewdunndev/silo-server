package apiv2

import (
	"context"
	"encoding/base64"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/Silo-Server/silo-server/internal/api/handlers"
	catalogpkg "github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/fspath"
)

const (
	opListCatalogFolder = "listCatalogFolder"
	folderIDPrefix      = "f_"
)

// CatalogFolderService reads one folder of a library
// (*handlers.CatalogHandler).
type CatalogFolderService interface {
	LibraryFolder(ctx context.Context, v handlers.ItemViewer, libraryID int, folder string, after *catalogpkg.LibraryFolderPosition, limit int) (handlers.LibraryFolderView, error)
}

// CatalogFolderInput is the listCatalogFolder query. The longest path Linux
// allows makes a folder_id of 5,464 characters.
type CatalogFolderInput struct {
	LibraryID ID     `query:"library_id" required:"true" doc:"The library to browse" example:"1"`
	FolderID  string `query:"folder_id" maxLength:"5464" doc:"The folder to open, as an earlier answer named it; absent opens the top level" example:"f_RXhhbXBsZSBBcnRpc3Q"`
	Limit     int    `query:"limit" minimum:"1" maximum:"100" default:"50" doc:"Page size; default 50, maximum 100"`
	Cursor    string `query:"cursor" doc:"Opaque continuation from page.next_cursor"`
	ArtworkQuery
}

// CatalogFolderRef names a folder of a library.
type CatalogFolderRef struct {
	ID   string `json:"id" doc:"Pass it as folder_id. It follows the folder's name and place, so renaming or moving the folder changes it" example:"f_RXhhbXBsZSBBcnRpc3Q"`
	Name string `json:"name" doc:"The folder's name on disk" example:"Example Artist"`
}

// CatalogFolderCard is a folder listed in another.
type CatalogFolderCard struct {
	CatalogFolderRef
	FileCount        int    `json:"file_count" doc:"Video files at any depth below the folder that the viewer can see" example:"12"`
	PictureURL       string `json:"picture_url,omitempty" format:"uri-reference" doc:"Presigned, short-lived. The picture the folder holds, else the poster of the first title below; absent when there is neither"`
	PictureThumbhash string `json:"picture_thumbhash,omitempty"`
}

// CatalogFolderFile is a video its title's page cannot tell apart.
type CatalogFolderFile struct {
	FileID          ID     `json:"file_id" example:"120"`
	ContentID       string `json:"content_id" doc:"The title the file is stored under"`
	DurationSeconds int    `json:"duration_seconds,omitempty" example:"540"`
}

// CatalogFolderEntry is one entry of a folder. The member kind names is set.
type CatalogFolderEntry struct {
	Kind      string             `json:"kind" doc:"folder, title, file or extra. Skip an entry of a kind you do not know" example:"title"`
	Folder    *CatalogFolderCard `json:"folder,omitempty"`
	Name      string             `json:"name,omitempty" doc:"The file name without extension, to show in place of the title: on every file entry, and on a title without a match or with the title and year of another in this folder"`
	Item      *CatalogItem       `json:"item,omitempty" doc:"With kind title: a movie, episode or other title with a page of its own"`
	FileCount int                `json:"file_count,omitempty" doc:"With kind title: the title's files directly in this folder, when there are several"`
	File      *CatalogFolderFile `json:"file,omitempty" doc:"With kind file: a video its title's page cannot tell apart from the title's other videos. Start it with this file_id, allow_alternate_versions false, start_position 0 and progress_persistence client: a saved position would be the whole title's"`
	Extra     *ItemExtraInfo     `json:"extra,omitempty" doc:"With kind extra"`
}

// CatalogFolderListing is one page of a folder: its folders, then its videos,
// each in natural name order.
type CatalogFolderListing struct {
	Folder  *CatalogFolderRef  `json:"folder,omitempty" doc:"The open folder; absent at the top level"`
	Parents []CatalogFolderRef `json:"parents" doc:"The folders above it, from the top down; empty, never null"`
	Collection[CatalogFolderEntry]
}

// CatalogFolderOutput is the listCatalogFolder response.
type CatalogFolderOutput struct {
	Body CatalogFolderListing
}

func registerCatalogFolders(reg *Registry) {
	cursors := NewCursors(reg.deps.CursorSecret)
	Register(reg, withOrigins(viewerOperation(humaOp(http.MethodGet, Prefix+"/catalog/folders", opListCatalogFolder, "catalog",
		"Browse a library by the folders its videos lie in, one level at a time; all the library's roots appear as one. The same 404 answers a library the viewer cannot see, one with folders_enabled off, a missing folder, and one that holds nothing the viewer can see.")),
		grantedApp(decideRefused("refused by decision: folder and file names are shown to the people the administrator chose to show them to, not to other apps"))),
		func(ctx context.Context, in *CatalogFolderInput) (*CatalogFolderOutput, error) {
			return reg.listCatalogFolder(ctx, cursors, in)
		})
}

func (reg *Registry) listCatalogFolder(ctx context.Context, cursors *Cursors, in *CatalogFolderInput) (*CatalogFolderOutput, error) {
	if reg.deps.CatalogFolders == nil || reg.deps.CatalogAccess == nil {
		return nil, unavailable("library folders")
	}
	viewer, p := reg.itemViewer(ctx, in.Artwork(), in.LibraryID, "")
	if p != nil {
		return nil, p
	}
	libraryID, p := in.LibraryID.positive("query.library_id")
	if p != nil {
		return nil, p
	}
	folder, ok := folderPathOf(in.FolderID)
	if !ok {
		return nil, NewProblem(TypeNotFound, "Folder not found")
	}
	scope := CursorScope{
		OperationID: opListCatalogFolder,
		Security:    strconv.Itoa(claimsFrom(ctx).UserID) + "/" + viewer.ProfileID + "/" + viewerScopeDigest(ctx),
		// The scope digest leaves out the quality ceiling, which hides files.
		Filter: "library_id=" + strconv.Itoa(libraryID) + "&folder_id=" + in.FolderID + "&limit=" + strconv.Itoa(in.Limit) +
			"&max_quality=" + viewer.Access.MaxPlaybackQuality + "&image_size=" + in.ImageSize + in.widthsCursorFilter(),
		Sort:       "kind,name",
		Tiebreaker: "entry",
	}
	var after *catalogpkg.LibraryFolderPosition
	if in.Cursor != "" {
		after = new(catalogpkg.LibraryFolderPosition)
		if p := cursors.Decode(scope, in.Cursor, after); p != nil {
			return nil, p
		}
	}
	view, err := reg.deps.CatalogFolders.LibraryFolder(ctx, viewer, libraryID, folder, after, in.Limit)
	if err != nil {
		return nil, serviceProblem(err)
	}
	next := ""
	if view.Next != nil {
		if next, err = cursors.Encode(scope, view.Next); err != nil {
			return nil, err
		}
	}
	out := CatalogFolderListing{Parents: []CatalogFolderRef{}, Collection: Paginated(reg.folderEntries(ctx, viewer.Access, view), next)}
	if folder != "" {
		out.Folder = new(folderRefOf(folder))
	}
	for i, c := range folder {
		if c == '/' {
			out.Parents = append(out.Parents, folderRefOf(folder[:i]))
		}
	}
	return &CatalogFolderOutput{Body: out}, nil
}

func (reg *Registry) folderEntries(ctx context.Context, access catalogpkg.AccessFilter, view handlers.LibraryFolderView) []CatalogFolderEntry {
	sel := reg.ratingSelection(ctx)
	entries := make([]CatalogFolderEntry, 0, len(view.Entries))
	var cards []*CatalogItem
	for _, e := range view.Entries {
		entry := CatalogFolderEntry{Kind: e.Kind, Name: e.Name}
		card, found := view.Cards[e.ContentID]
		switch e.Kind {
		case catalogpkg.LibraryFolderEntryFolder:
			entry.Name = ""
			entry.Folder = &CatalogFolderCard{CatalogFolderRef: folderRefOf(e.Path), FileCount: e.FileCount}
			if own := view.Pictures[e.PicturePath]; own != "" {
				entry.Folder.PictureURL, entry.Folder.PictureThumbhash = own, e.PictureThumbhash
			} else if found {
				entry.Folder.PictureURL, entry.Folder.PictureThumbhash = card.PosterURL, card.PosterThumbhash
			}
		case catalogpkg.LibraryFolderEntryTitle:
			if !found {
				continue
			}
			entry.Item = new(catalogItemOfListing(card, sel))
			cards = append(cards, entry.Item)
			if e.FileCount > 1 {
				entry.FileCount = e.FileCount
			}
		case catalogpkg.LibraryFolderEntryFile:
			entry.File = &CatalogFolderFile{FileID: IDFromInt(int64(e.FileID)), ContentID: e.ContentID, DurationSeconds: e.DurationSeconds}
		case catalogpkg.LibraryFolderEntryExtra:
			extra, found := view.Extras[e.ContentID]
			if !found {
				continue
			}
			entry.Extra = &itemExtrasOf([]catalogpkg.ItemExtraInfo{extra})[0]
		}
		entries = append(entries, entry)
	}
	reg.attachCustomOverlays(ctx, access, cards...)
	return entries
}

func folderRefOf(folder string) CatalogFolderRef {
	return CatalogFolderRef{ID: folderIDPrefix + base64.RawURLEncoding.EncodeToString([]byte(folder)), Name: fspath.Display(path.Base(folder))}
}

// folderPathOf is the path below the library's roots a folder ID holds, ""
// for no ID.
func folderPathOf(id string) (string, bool) {
	if id == "" {
		return "", true
	}
	encoded, ok := strings.CutPrefix(id, folderIDPrefix)
	folder, err := base64.RawURLEncoding.DecodeString(encoded)
	return string(folder), ok && err == nil && len(folder) > 0
}
