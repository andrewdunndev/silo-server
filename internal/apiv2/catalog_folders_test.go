package apiv2

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Silo-Server/silo-server/internal/api/handlers"
	catalogpkg "github.com/Silo-Server/silo-server/internal/catalog"
)

type fakeCatalogFolders struct{}

func (fakeCatalogFolders) LibraryFolder(context.Context, handlers.ItemViewer, int, string, *catalogpkg.LibraryFolderPosition, int) (handlers.LibraryFolderView, error) {
	return handlers.LibraryFolderView{
		Entries: []catalogpkg.LibraryFolderEntry{
			{Kind: "folder", Name: "Live", Path: "Example Artist/Live", ContentID: "local-1", FileCount: 12, PicturePath: "local/folders/live", PictureThumbhash: "own"},
			{Kind: "folder", Name: "Studio", Path: "Example Artist/Studio", ContentID: "local-1", FileCount: 3},
			{Kind: "title", Name: "02 - Second Set", ContentID: "local-2", FileCount: 2},
			{Kind: "file", Name: "03 - Encore", ContentID: "local-4", FileID: 120, DurationSeconds: 540},
			{Kind: "extra", ContentID: "local-3"},
		},
		Pictures: map[string]string{"local/folders/live": "https://images.example/live"},
		Next:     &catalogpkg.LibraryFolderPosition{Name: "Backstage", Tie: "extra:local-3"},
		Cards: map[string]handlers.CollectionItemView{
			"local-1": {ContentID: "local-1", PosterURL: "https://images.example/poster"},
			"local-2": {ContentID: "local-2", PlayContentID: "local-2", Type: "movie", Title: "Second Set", Status: "unmatched"},
		},
		Extras: map[string]catalogpkg.ItemExtraInfo{"local-3": {ContentID: "local-3", Kind: "interview", Title: "Backstage", FileID: 121}},
	}, nil
}

func catalogFolderFixtureCases() []fixtureCase {
	return []fixtureCase{{name: "list_catalog_folder_ok", operationID: opListCatalogFolder, method: "GET",
		path: Prefix + "/catalog/folders?library_id=12&folder_id=" + folderRefOf("Example Artist").ID, headers: viewerHeaders(), status: 200,
		assertHeaders: []string{"Content-Type", "Cache-Control"}, schema: "#/components/schemas/CatalogFolderListing",
		scenario: "One folder of a library with an entry of each kind and a further page."}}
}

// TestGrantedAppReadsFoldersOff: an app the viewer authorized may not list
// folders, so it is told no library has them.
func TestGrantedAppReadsFoldersOff(t *testing.T) {
	h := newTestHandler(t, fixtureDeps())
	for token, want := range map[string]string{memberToken: "true", grantedAppToken: "false"} {
		for path, member := range map[string]string{"/user/libraries": "folders_enabled", "/user/libraries/capabilities": "supports_folders"} {
			if body := do(t, h, http.MethodGet, Prefix+path, "", bearer(token)).Body.String(); !strings.Contains(body, `"`+member+`":`+want) {
				t.Errorf("%s as %s: %s, want %s %s", path, token, body, member, want)
			}
		}
	}
}
