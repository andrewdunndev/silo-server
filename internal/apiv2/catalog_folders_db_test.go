package apiv2

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Silo-Server/silo-server/internal/access"
	"github.com/Silo-Server/silo-server/internal/api/handlers"
	apimw "github.com/Silo-Server/silo-server/internal/api/middleware"
	catalogpkg "github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/scanner"
)

// folderAPI is the v2 router over the real catalog, with one library that has
// folder browsing on, for a viewer who may open only it and the off library.
type folderAPI struct {
	*testing.T
	http.Handler
	pool         *pgxpool.Pool
	id           string
	library, off int
}

func newFolderAPI(t *testing.T) *folderAPI {
	pool := viewerAccessTestPool(t)
	f := &folderAPI{T: t, pool: pool, id: "folders-" + uuid.NewString()}
	f.library, f.off = seedLibrary(t, pool, f.id), seedLibrary(t, pool, f.id+"-off")
	mustExec(t, pool, `UPDATE media_folders SET type='mixed', folders_enabled=(id=$1) WHERE id=ANY($2)`, f.library, []int{f.library, f.off})
	mustExec(t, pool, `INSERT INTO media_folder_paths(media_folder_id,path) VALUES($1,'/media/'||$2)`, f.library, f.id)
	t.Cleanup(func() { mustExec(t, pool, `DELETE FROM media_items WHERE content_id LIKE $1`, f.id+"%") })

	items, episodes, seasons := catalogpkg.NewItemRepository(pool), catalogpkg.NewEpisodeRepository(pool), catalogpkg.NewSeasonRepository(pool)
	detail := catalogpkg.NewDetailService(items, episodes, seasons, catalogpkg.NewPersonRepository(pool), scanner.NewFileRepository(pool))
	itemsH := handlers.NewItemsHandler(catalogpkg.NewBrowseRepository(pool), items, episodes, seasons, nil, nil, nil, detail, nil)
	folders := handlers.NewCatalogHandler(catalogpkg.NewCatalogResolver(catalogpkg.NewBrowseRepository(pool), items).WithEpisodeRepository(episodes), itemsH)
	folders.SetFolderRepository(catalogpkg.NewFolderRepository(pool))
	deps, _ := catalogDeps(t)
	deps.ViewerAccess = apimw.NewViewerAccessMiddleware(policyResolver{scope: &access.Scope{
		AllowedLibraryIDs: []int{f.library, f.off}, LibrariesRestricted: true, MaturityLimits: access.MaturityLimits{MaxContentRating: "PG"}, MaxPlaybackQuality: "1080p"}})
	deps.CatalogAccess, deps.CatalogBrowse, deps.CatalogFolders, deps.Watch = itemsH, folders, folders, itemsH
	f.Handler = newTestHandler(t, deps)
	return f
}

// add stores a title for viewers of an age with one file and returns the title's and the file's ID.
func (f *folderAPI) add(kind, status string, age int, file string) (title string, fileID int) {
	f.Helper()
	title = f.id + "-" + uuid.NewString()
	mustExec(f.T, f.pool, `INSERT INTO media_items(content_id,type,title,status,genres,content_rating_age) VALUES($1,$2,'Shown title',$3,'{}',$4)`, title, kind, status, age)
	mustExec(f.T, f.pool, `INSERT INTO media_item_libraries(content_id,media_folder_id) VALUES($1,$2)`, title, f.library)
	return title, f.addFile("content_id", title, file)
}

func (f *folderAPI) addFile(owner, id, file string) (fileID int) {
	f.Helper()
	if err := f.pool.QueryRow(context.Background(), `INSERT INTO media_files(`+owner+`,media_folder_id,file_path,resolution,container,file_size,duration,hdr) VALUES($1,$2,'/media/'||$3||$4,'1080p','mkv',1,60,false) RETURNING id`,
		id, f.library, f.id, file).Scan(&fileID); err != nil {
		f.Fatal(err)
	}
	return fileID
}

func (f *folderAPI) get(path string) (int, string) {
	f.Helper()
	rec := do(f.T, f, http.MethodGet, Prefix+path, "", viewerHeaders())
	return rec.Code, rec.Body.String()
}

// TestFolderResponseHasNoServerPath reads a whole tree entry by entry. Folder
// names, the names of a file entry and of an unmatched title, and an extra's
// title are shown; no answer, folder ID or cursor names a root, and none names
// the file of a matched title or of an extra.
func TestFolderResponseHasNoServerPath(t *testing.T) {
	f := newFolderAPI(t)
	f.add("series", "matched", 8, "/Course/01 - Glue.mkv")
	film, _ := f.add("movie", "matched", 8, "/Films/private-release.mkv")
	f.add("movie", "unmatched", 8, "/Films/02 - Setup.mkv")
	mustExec(t, f.pool, `INSERT INTO media_extras(content_id,parent_id,kind,title) VALUES($1||'-x',$1,'interview','Backstage')`, film)
	f.addFile("extra_id", film+"-x", "/Films/private-extra.mkv")

	var all strings.Builder
	var walk func(folder, cursor string)
	walk = func(folder, cursor string) {
		code, body := f.get("/catalog/folders?limit=1&library_id=" + strconv.Itoa(f.library) + folder + cursor)
		var page CatalogFolderListing
		if err := json.Unmarshal([]byte(body), &page); err != nil || code != http.StatusOK {
			t.Fatalf("%q: %d %s", folder, code, body)
		}
		all.WriteString(body)
		for _, e := range page.Items {
			if e.Folder != nil {
				walk("&folder_id="+e.Folder.ID, "")
			}
		}
		if next := page.Page.NextCursor; next != "" {
			walk(folder, "&cursor="+next)
		}
	}
	walk("", "")
	got := all.String()
	for _, encoded := range regexp.MustCompile(`"(?:f_|eyJ)[\w-]+`).FindAllString(got, -1) {
		plain, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(encoded[1:], "f_"))
		if err != nil {
			t.Fatalf("%s: %v", encoded, err)
		}
		all.Write(plain)
	}
	for _, want := range []string{`"Course"`, `"Films"`, `"01 - Glue"`, `"02 - Setup"`, `"Backstage"`} {
		if !strings.Contains(got, want) {
			t.Errorf("no answer holds %s", want)
		}
	}
	for _, secret := range []string{"/media", ".mkv", "private"} {
		if strings.Contains(all.String(), secret) {
			t.Errorf("an answer holds %q: %s", secret, all.String())
		}
	}
}

// TestFolderCardsAreTheLibraryCardsDB: a title in a folder is the card the
// library's own list shows, with its play target, match state and badges. Only
// added_at is missing, which a card shows in a list sorted by it.
func TestFolderCardsAreTheLibraryCardsDB(t *testing.T) {
	f := newFolderAPI(t)
	film, _ := f.add("movie", "unmatched", 8, "/film.mkv")
	var library struct{ Items []CatalogItem }
	var folder CatalogFolderListing
	for path, into := range map[string]any{"/catalog": &library, "/catalog/folders": &folder} {
		if code, body := f.get(path + "?library_id=" + strconv.Itoa(f.library)); code != http.StatusOK || json.Unmarshal([]byte(body), into) != nil {
			t.Fatalf("%s: %d %s", path, code, body)
		}
	}
	want := library.Items[0]
	want.AddedAt = nil
	if want.PlayContentID != film || want.Status != "unmatched" || want.OverlaySummary == nil {
		t.Fatalf("the library's card is %+v", want)
	}
	if got := *folder.Items[0].Item; !reflect.DeepEqual(got, want) {
		t.Errorf("card = %+v, want %+v", got, want)
	}
}

// TestFolderListingOffIsNotFound: a library with folder browsing off, one the
// viewer cannot open, a missing one, a disabled one, a missing folder and a
// folder that holds only a hidden title answer alike, so nothing tells them apart.
func TestFolderListingOffIsNotFound(t *testing.T) {
	f := newFolderAPI(t)
	f.add("movie", "matched", 8, "/Shown/film.mkv")
	f.add("movie", "matched", 17, "/Hidden/film.mkv")
	closed := seedLibrary(t, f.pool, f.id+"-closed")
	mustExec(t, f.pool, `UPDATE media_folders SET folders_enabled=true WHERE id=$1`, closed)
	at := func(library int, folder string) string {
		return "/catalog/folders?library_id=" + strconv.Itoa(library) + "&folder_id=" + folderRefOf(folder).ID
	}
	if code, body := f.get(at(f.library, "Shown")); code != http.StatusOK {
		t.Fatalf("a visible folder: %d %s", code, body)
	}
	instance := regexp.MustCompile(`"instance":"[^"]*"`)
	_, want := f.get(at(f.library, "Missing"))
	want = instance.ReplaceAllString(want, "")
	check := func(name, path string) {
		t.Helper()
		if code, body := f.get(path); code != http.StatusNotFound || instance.ReplaceAllString(body, "") != want {
			t.Errorf("%s: %d %s, want 404 %s", name, code, body, want)
		}
	}
	for name, path := range map[string]string{
		"off": at(f.off, "Shown"), "closed": at(closed, "Shown"), "missing library": at(1<<30, "Shown"), "hidden": at(f.library, "Hidden"),
		"off, top level": "/catalog/folders?library_id=" + strconv.Itoa(f.off),
		"malformed ID":   "/catalog/folders?folder_id=x&library_id=" + strconv.Itoa(f.library),
	} {
		check(name, path)
	}
	mustExec(t, f.pool, `UPDATE media_folders SET enabled=false WHERE id=$1`, f.library)
	check("disabled", at(f.library, "Shown"))
}

// TestWatchStateSeriesFile: a series answers only for a file of its own that
// belongs to no episode, and then with that file alone.
func TestWatchStateSeriesFile(t *testing.T) {
	f := newFolderAPI(t)
	series, first := f.add("series", "matched", 8, "/Course/01 - Glue.mkv")
	second := f.addFile("content_id", series, "/Course/02 - Clamps.mkv")
	_, other := f.add("movie", "matched", 8, "/film.mkv")
	mustExec(t, f.pool, `INSERT INTO seasons(content_id,series_id,season_number) VALUES($1||'-s',$1,1)`, series)
	mustExec(t, f.pool, `INSERT INTO episodes(content_id,series_id,season_id,season_number,episode_number,title) VALUES($1||'-e',$1,$1||'-s',1,1,'One')`, series)
	episode := f.addFile("content_id", series, "/Course/s01e01.mkv")
	mustExec(t, f.pool, `UPDATE media_files SET episode_id=$1||'-e' WHERE id=$2`, series, episode)
	tooSharp := f.addFile("content_id", series, "/Course/03 - Planes.mkv")
	mustExec(t, f.pool, `UPDATE media_files SET resolution='2160p' WHERE id=$1`, tooSharp)

	for _, file := range []int{first, second} {
		code, body := f.get("/watch/" + series + "?file_id=" + strconv.Itoa(file))
		var got WatchDetail
		if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusOK {
			t.Fatalf("own file: %d %s", code, body)
		}
		if len(got.Versions) != 1 || got.Versions[0].FileID != IDFromInt(int64(file)) {
			t.Errorf("versions = %+v, want only file %d", got.Versions, file)
		}
	}
	for name, query := range map[string]string{
		"no file": "", "an episode's file": "?file_id=" + strconv.Itoa(episode), "another title's file": "?file_id=" + strconv.Itoa(other),
		"a file above the viewer's quality": "?file_id=" + strconv.Itoa(tooSharp),
	} {
		if code, body := f.get("/watch/" + series + query); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s, want 422", name, code, body)
		}
	}
}

// noScans takes every scan a library change queues and runs none.
type noScans struct{}

func (noScans) EnqueueLibraryScan(context.Context, int, string) (bool, error) { return true, nil }
func (noScans) EnqueueScan(context.Context, int, string, string, string) (bool, error) {
	return true, nil
}
func (noScans) CancelAcceptedByLibrary(context.Context, int) (int, error) { return 0, nil }
func (noScans) CancelByLibrary(context.Context, int) (int, error)         { return 0, nil }

// TestLibraryFoldersSwitchDB saves the switch through the admin operations. An
// update that leaves it out keeps it, a type without folder browsing refuses it,
// and changing to such a type turns it off.
func TestLibraryFoldersSwitchDB(t *testing.T) {
	pool := viewerAccessTestPool(t)
	libraries := handlers.NewLibraryHandler(catalogpkg.NewFolderRepository(pool), nil, nil, pool, nil)
	libraries.ScanQueue = noScans{}
	deps, _ := libraryDeps(t)
	deps.LibraryAdmin, deps.UserLibraries = libraries, libraries
	h := newTestHandler(t, deps)
	send := func(method, path, body string) (id string, code int) {
		t.Helper()
		rec := do(t, h, method, Prefix+path, body, bearer(adminToken))
		var lib Library
		if rec.Code < 300 {
			decodeJSON(t, rec.Body, &lib)
			return string(lib.ID), rec.Code
		}
		if !strings.Contains(rec.Body.String(), "folders_enabled") {
			t.Fatalf("%s %s %s: %d %s", method, path, body, rec.Code, rec.Body)
		}
		return "", rec.Code
	}
	create := `{"name":"Folders switch","paths":["` + t.TempDir() + `"],"folders_enabled":true,"type":"`
	for _, kind := range []string{"audiobooks", "ebooks", "podcasts", "manga"} {
		if _, code := send(http.MethodPost, "/libraries", create+kind+`"}`); code != http.StatusUnprocessableEntity {
			t.Errorf("create %s with folders on: %d, want 422", kind, code)
		}
	}
	id, _ := send(http.MethodPost, "/libraries", create+`mixed"}`)
	t.Cleanup(func() { mustExec(t, pool, `DELETE FROM media_folders WHERE id=$1::int`, id) })
	check := func(step string, want bool) {
		t.Helper()
		for _, path := range []string{"/libraries", "/user/libraries"} {
			var list struct{ Items []UserLibrary }
			decodeJSON(t, do(t, h, http.MethodGet, Prefix+path, "", bearer(adminToken)).Body, &list)
			at := slices.IndexFunc(list.Items, func(l UserLibrary) bool { return string(l.ID) == id })
			if at < 0 || list.Items[at].FoldersEnabled != want {
				t.Errorf("%s: %s reads %+v, want folders %v", step, path, list.Items, want)
			}
		}
	}
	check("create", true)
	for _, step := range []struct {
		body string
		want bool
	}{
		{`{"name":"Folders renamed"}`, true}, {`{"folders_enabled":false}`, false}, {`{"folders_enabled":true}`, true}, {`{"type":"audiobooks"}`, false},
	} {
		send(http.MethodPatch, "/libraries/"+id, step.body)
		check(step.body, step.want)
	}
	if _, code := send(http.MethodPatch, "/libraries/"+id, `{"folders_enabled":true}`); code != http.StatusUnprocessableEntity {
		t.Errorf("turning it on for audiobooks: %d, want 422", code)
	}
}
