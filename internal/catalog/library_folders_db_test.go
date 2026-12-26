package catalog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Silo-Server/silo-server/internal/access"
)

// folderFixture is one library of its own under a unique root.
type folderFixture struct {
	*testing.T
	pool    *pgxpool.Pool
	repo    *FolderRepository
	id      string
	library int
	seed    [4][]string // path, title, type and status of each queued file
}

func newFolderFixture(t *testing.T, roots ...string) *folderFixture {
	pool := collectionSortTestPool(t)
	f := &folderFixture{T: t, pool: pool, repo: NewFolderRepository(pool), id: "folders-" + uuid.NewString()}
	f.library = f.addLibrary(roots...)
	t.Cleanup(func() {
		f.exec(`DELETE FROM media_items WHERE content_id LIKE $1`, f.id+"%")
	})
	return f
}

func (f *folderFixture) addLibrary(roots ...string) (id int) {
	f.Helper()
	if err := f.pool.QueryRow(f.Context(), `INSERT INTO media_folders(type,name,enabled) VALUES('mixed',$1,true) RETURNING id`, f.id).Scan(&id); err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { f.exec(`DELETE FROM media_folders WHERE id=$1`, id) })
	for _, root := range roots {
		f.exec(`INSERT INTO media_folder_paths(media_folder_id,path) VALUES($1,$2)`, id, "/"+f.id+root)
	}
	return id
}

func (f *folderFixture) exec(sql string, args ...any) {
	f.Helper()
	// Cleanups run after the test's context is done.
	if _, err := f.pool.Exec(context.WithoutCancel(f.Context()), sql, args...); err != nil {
		f.Fatalf("%s: %v", sql, err)
	}
}

// add queues one present file, stored by the next flush. Files with the same
// title share one item.
func (f *folderFixture) add(file, title, kind, status string) {
	for i, v := range []string{"/" + f.id + file, f.id + "-" + title, kind, status} {
		f.seed[i] = append(f.seed[i], v)
	}
}

func (f *folderFixture) flush() {
	f.Helper()
	files, titles := f.seed[0], f.seed[1]
	f.exec(`INSERT INTO media_items(content_id,type,title,status,genres,content_rating_age)
		SELECT DISTINCT id,kind,id,status,'{}'::text[],8 FROM unnest($1::text[],$2::text[],$3::text[]) t(id,kind,status) ON CONFLICT DO NOTHING`, titles, f.seed[2], f.seed[3])
	f.exec(`INSERT INTO media_item_libraries(content_id,media_folder_id) SELECT DISTINCT unnest($1::text[]),$2::int ON CONFLICT DO NOTHING`, titles, f.library)
	f.exec(`INSERT INTO media_files(content_id,media_folder_id,file_path,resolution,observed_root_path)
		SELECT id,$3,file,'1080p',regexp_replace(file,'/[^/]*$','') FROM unnest($1::text[],$2::text[]) t(id,file)`, titles, files, f.library)
	f.seed = [4][]string{}
}

// addSeries stores a series and its episodes, all in the library.
func (f *folderFixture) addSeries(series string, episodes ...string) {
	f.Helper()
	series = f.id + "-" + series
	f.exec(`INSERT INTO media_items(content_id,type,title,genres,content_rating_age) VALUES($1,'series',$1,'{}',8)`, series)
	f.exec(`INSERT INTO media_item_libraries(content_id,media_folder_id) VALUES($1,$2)`, series, f.library)
	for i, episode := range episodes {
		f.exec(`INSERT INTO episodes(content_id,series_id,season_number,episode_number,title) VALUES($1,$2,1,$3,'')`, f.id+"-"+episode, series, i+1)
		f.exec(`INSERT INTO episode_libraries(episode_id,media_folder_id) VALUES($1,$2)`, f.id+"-"+episode, f.library)
	}
}

// level reads one whole level in pages of limit.
func (f *folderFixture) level(folder string, filter AccessFilter, limit int) []LibraryFolderEntry {
	f.Helper()
	var all []LibraryFolderEntry
	var after *LibraryFolderPosition
	for {
		page, next, err := f.repo.ListLibraryFolder(f.Context(), f.library, folder, filter, after, limit)
		if err != nil {
			f.Fatalf("list %q: %v", folder, err)
		}
		if all = append(all, page...); next == nil {
			return all
		} else if after != nil && next.compare(*after) <= 0 {
			f.Fatalf("list %q: the next page starts at %v again", folder, *next)
		}
		after = next
	}
}

func shownNames(entries []LibraryFolderEntry) []string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = cmp.Or(e.Name, e.ContentID[strings.LastIndex(e.ContentID, "-")+1:])
	}
	return names
}

// TestFolderWalkReachesEveryTitleDB opens every folder of a nested tree. Each
// present file must be counted by the folders above it and by one entry of its
// own folder.
func TestFolderWalkReachesEveryTitleDB(t *testing.T) {
	f := newFolderFixture(t, "")
	// The folders and videos of each level, spread over the folders above. Every
	// other level of folders holds no video directly.
	parents := []string{""}
	for depth, level := range []struct{ folders, videos int }{{4, 2}, {6, 0}, {2, 20}, {2, 0}, {0, 7}} {
		for i := range level.videos {
			f.add(fmt.Sprintf("%s/%d - Part.mkv", parents[i%len(parents)], i), fmt.Sprintf("tree%dv%d", depth, i), "movie", []string{"matched", "unmatched"}[i%2])
		}
		folders := make([]string, level.folders)
		for i := range folders {
			folders[i] = fmt.Sprintf("%s/Folder %d", parents[i%len(parents)], i)
		}
		parents = folders
	}
	for i := range 120 { // more than two pages
		f.add(fmt.Sprintf("/Long/%d.mkv", i), fmt.Sprintf("long%d", i), "movie", "matched")
	}
	for i := range 10 {
		f.add(fmt.Sprintf("/Course/Season 1/Lesson %d.mkv", i), "course", "series", "matched")
	}
	for _, name := range []string{"01 - Intro", "02 - Setup", "03 - Tools"} {
		f.add("/Workshop (2019)/"+name+".mkv", "workshop", "movie", "matched")
	}
	f.add("/Film (2020)/Film (2020) 1080p.mkv", "film", "movie", "matched")
	f.add("/Film (2020)/Film (2020) 2160p.mkv", "film", "movie", "matched")
	f.flush()
	f.exec(`INSERT INTO media_files(content_id,media_folder_id,file_path,missing_since) VALUES($1,$2,$3,now())`, f.id+"-film", f.library, "/"+f.id+"/Gone/Film.mkv")

	f.exec(`ANALYZE media_files, media_items, media_item_libraries`)

	below, direct := map[string]int{}, map[string]int{}
	rows, err := f.pool.Query(t.Context(), `SELECT file_path FROM media_files WHERE media_folder_id=$1 AND missing_since IS NULL`, f.library)
	if err != nil {
		t.Fatal(err)
	}
	files, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		dir := strings.TrimPrefix(path.Dir(file), "/"+f.id)
		for direct[dir]++; dir != ""; dir = strings.TrimSuffix(path.Dir(dir), "/") {
			below[dir]++
		}
	}
	entryCount := map[string]int{}
	var walk func(folder string)
	walk = func(folder string) {
		for _, e := range f.level(folder, AccessFilter{}, 50) {
			at := strings.TrimSuffix("/"+folder, "/")
			if e.Kind != LibraryFolderEntryFolder {
				direct[at] -= e.FileCount
				entryCount[at]++
				continue
			}
			if e.FileCount != below["/"+e.Path] {
				t.Errorf("%s counts %d files, has %d", e.Path, e.FileCount, below["/"+e.Path])
			}
			walk(e.Path)
		}
	}
	walk("")
	for dir, left := range direct {
		if left != 0 {
			t.Errorf("%s: %d files without an entry", dir, left)
		}
	}
	for dir, want := range map[string]int{"/Course/Season 1": 10, "/Workshop (2019)": 3, "/Film (2020)": 1} {
		if entryCount[dir] != want {
			t.Errorf("%s has %d entries, want %d", dir, entryCount[dir], want)
		}
	}
}

// TestFolderListingHidesRestrictedDB gives every access rule a title that
// breaks only that rule, alone in one folder and first in a shared one.
func TestFolderListingHidesRestrictedDB(t *testing.T) {
	f := newFolderFixture(t, "")
	hidden := f.addLibrary()
	for name, breakRule := range map[string]string{
		"library": `UPDATE media_item_libraries SET media_folder_id=` + fmt.Sprint(hidden) + ` WHERE content_id=$1`,
		"hidden":  `INSERT INTO media_item_libraries(content_id,media_folder_id) VALUES($1,` + fmt.Sprint(hidden) + `)`,
		"rating":  `UPDATE media_items SET content_rating_age=18 WHERE content_id=$1`,
		"tag":     `UPDATE media_items SET custom_tags='{private}' WHERE content_id=$1`,
		"type":    `UPDATE media_items SET type='podcast' WHERE content_id=$1`,
		"quality": `UPDATE media_files SET resolution='2160p' WHERE content_id=$1`,
	} {
		f.add("/Only "+name+"/a.mkv", name, "movie", "matched")
		f.add("/Shared "+name+"/a.mkv", name, "movie", "matched")
		f.add("/Shared "+name+"/b.mkv", "open"+name, "movie", "matched")
		f.flush()
		f.exec(breakRule, f.id+"-"+name)
	}
	// An episode follows its series, an extra its film.
	id, dir := f.id+"-rating", "/"+f.id+"/Only rating/"
	f.addSeries("rating-s", "rating-e")
	f.exec(`UPDATE media_items SET content_rating_age=18 WHERE content_id=$1||'-s'`, id)
	f.exec(`INSERT INTO media_extras(content_id,parent_id,kind) VALUES($1||'-x',$1,'interview')`, id)
	f.exec(`INSERT INTO media_files(content_id,episode_id,extra_id,media_folder_id,file_path)
		VALUES($1||'-s',$1||'-e',NULL,$2,$3||'e.mkv'), (NULL,NULL,$1||'-x',$2,$3||'x.mkv')`, id, f.library, dir)
	var kinds []string
	for _, e := range f.level("Only rating", AccessFilter{}, 50) {
		kinds = append(kinds, e.Kind+strings.TrimPrefix(e.ContentID, id))
	}
	if !slices.Equal(kinds, []string{"title", "title-e", "extra-x"}) && !slices.Equal(kinds, []string{"extra-x", "title", "title-e"}) {
		t.Errorf("a film, an episode and an extra list as %v", kinds)
	}
	for name, filter := range map[string]AccessFilter{
		"library": {AllowedLibraryIDs: []int{f.library}},
		"hidden":  {DisabledLibraryIDs: []int{hidden}},
		"rating":  {MaturityLimits: access.MaturityLimits{MaxContentRating: "PG-13"}},
		"tag":     {MaturityLimits: access.MaturityLimits{ExcludedTags: []string{"private"}}},
		"type":    {ExcludedMediaTypes: []string{"podcast"}},
		"quality": {MaxPlaybackQuality: "1080p"},
	} {
		t.Run(name, func(t *testing.T) {
			var shared bool
			for _, e := range f.level("", filter, 50) {
				if e.Name == "Only "+name {
					t.Errorf("folder %q is listed", e.Name)
				}
				if e.Name == "Shared "+name {
					shared = true
					if e.FileCount != 1 || e.ContentID != f.id+"-open"+name {
						t.Errorf("shared folder shows %d files and the poster of %s", e.FileCount, e.ContentID)
					}
				}
			}
			if !shared {
				t.Error("the folder with an allowed title is missing")
			}
			if got := f.level("Shared "+name, filter, 50); len(got) != 1 || got[0].ContentID != f.id+"-open"+name {
				t.Errorf("shared folder lists %v", got)
			}
			for _, folder := range []string{"Only " + name, "Never existed"} {
				if _, _, err := f.repo.ListLibraryFolder(t.Context(), f.library, folder, filter, nil, 50); !errors.Is(err, ErrLibraryFolderNotFound) {
					t.Errorf("%s answers %v", folder, err)
				}
			}
		})
	}
	for name, filter := range map[string]AccessFilter{"not allowed": {AllowedLibraryIDs: []int{hidden}}, "none allowed": {AllowedLibraryIDs: []int{}}, "disabled": {DisabledLibraryIDs: []int{f.library}}} {
		if _, _, err := f.repo.ListLibraryFolder(t.Context(), f.library, "", filter, nil, 50); !errors.Is(err, ErrLibraryFolderNotFound) {
			t.Errorf("library %s answers %v", name, err)
		}
	}
	// The first file is hidden, so the name must come from the second.
	f.add("/Versions/a secret.mkv", "local", "movie", "unmatched")
	f.add("/Versions/b shown.mkv", "local", "movie", "unmatched")
	f.flush()
	f.exec(`UPDATE media_files SET resolution='2160p' WHERE file_path=$1`, "/"+f.id+"/Versions/a secret.mkv")
	if got := shownNames(f.level("Versions", AccessFilter{MaxPlaybackQuality: "1080p"}, 50)); !slices.Equal(got, []string{"b shown"}) {
		t.Errorf("an unmatched title shows %v", got)
	}
}

// TestFolderEpisodesWithoutCardDB: an episode also needs a library of its own
// that the viewer sees, and a parent that is a series, or no card shows it. Its
// folder must then not be listed or count it, for an administrator either.
func TestFolderEpisodesWithoutCardDB(t *testing.T) {
	f := newFolderFixture(t, "")
	hidden := f.addLibrary()
	f.addSeries("show", "open", "elsewhere", "nowhere")
	f.addSeries("feed", "podcast")
	f.exec(`INSERT INTO episode_libraries(episode_id,media_folder_id) VALUES($1,$2)`, f.id+"-elsewhere", hidden)
	f.exec(`DELETE FROM episode_libraries WHERE episode_id=$1`, f.id+"-nowhere")
	f.exec(`UPDATE media_items SET type='podcast' WHERE content_id=$1`, f.id+"-feed")
	episodes := []string{"elsewhere", "nowhere", "open", "podcast"}
	for _, episode := range episodes {
		f.exec(`INSERT INTO media_files(content_id,episode_id,media_folder_id,file_path)
			SELECT series_id,content_id,$2,'/'||$3||folder||$4||'.mkv' FROM episodes, unnest(ARRAY['/Only '||$4||'/', '/Shared/']) folder WHERE content_id=$1`,
			f.id+"-"+episode, f.library, f.id, episode)
	}
	for name, tc := range map[string]struct {
		filter AccessFilter
		want   []string
	}{
		"no limit":       {AccessFilter{}, []string{"elsewhere", "open"}},
		"library list":   {AccessFilter{AllowedLibraryIDs: []int{f.library}}, []string{"elsewhere", "open"}},
		"hidden library": {AccessFilter{DisabledLibraryIDs: []int{hidden}}, []string{"open"}},
		"both":           {AccessFilter{AllowedLibraryIDs: []int{f.library}, DisabledLibraryIDs: []int{hidden}}, []string{"open"}},
	} {
		t.Run(name, func(t *testing.T) {
			var folders []string
			for _, episode := range tc.want {
				folders = append(folders, "Only "+episode)
			}
			top := f.level("", tc.filter, 50)
			if got := shownNames(top); !slices.Equal(got, append(folders, "Shared")) {
				t.Fatalf("folders are %q, want %q and Shared", got, folders)
			}
			if got := top[len(top)-1].FileCount; got != len(tc.want) {
				t.Errorf("Shared counts %d files, want %d", got, len(tc.want))
			}
			for _, e := range top {
				var ids []string
				for _, video := range f.level(e.Path, tc.filter, 50) {
					ids = append(ids, video.ContentID)
				}
				cards, err := NewItemRepository(f.pool).GetSearchItemsByIDsWithAccess(t.Context(), ids, tc.filter)
				if err != nil || len(cards) != e.FileCount || len(ids) != e.FileCount {
					t.Errorf("%s counts %d files, lists %q and has %d cards (%v)", e.Path, e.FileCount, ids, len(cards), err)
				}
			}
			for _, episode := range episodes {
				_, _, err := f.repo.ListLibraryFolder(t.Context(), f.library, "Only "+episode, tc.filter, nil, 50)
				if hidden := !slices.Contains(tc.want, episode); hidden != errors.Is(err, ErrLibraryFolderNotFound) {
					t.Errorf("Only %s answers %v", episode, err)
				}
			}
		})
	}
}

// TestFolderPagesAreStableDB adds a folder and a video before and after the
// place a reader has reached. No entry may repeat or be skipped.
func TestFolderPagesAreStableDB(t *testing.T) {
	f := newFolderFixture(t, "")
	long := strings.Repeat("é", 130)
	folders := []string{"3", "4", "20", "100", "A 1", "a 01", "b", long + "1", long + "2"}
	videos := []string{"1 One", "02 Two", "11 Eleven", "c"}
	for i, name := range folders {
		f.add("/"+name+"/v.mkv", fmt.Sprintf("d%d", i), "movie", "matched")
	}
	for i, name := range videos {
		f.add("/"+name+".mkv", fmt.Sprintf("v%d", i), "movie", "unmatched")
	}
	f.flush()
	want := shownNames(f.level("", AccessFilter{}, 50))
	if !slices.Equal(want, slices.Concat([]string{"3", "4", "20", "100", "A 1", "a 01", "b", long + "1", long + "2"}, videos)) {
		t.Fatalf("order is %q", want)
	}
	var got []string
	var after *LibraryFolderPosition
	for page := 0; page == 0 || after != nil && page < 20; page++ {
		entries, next, err := f.repo.ListLibraryFolder(t.Context(), f.library, "", AccessFilter{}, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		got, after = append(got, shownNames(entries)...), next
		switch page {
		case 2:
			f.add("/1/v.mkv", "early", "movie", "matched")
			f.add("/b 2/v.mkv", "late", "movie", "matched")
		case 5:
			f.add("/0 Zero.mkv", "earlyvideo", "movie", "unmatched")
			f.add("/12 Twelve.mkv", "latevideo", "movie", "unmatched")
		}
		f.flush()
	}
	want = slices.Insert(want, 7, "b 2")
	want = slices.Insert(want, 13, "12 Twelve")
	if !slices.Equal(got, want) {
		t.Errorf("pages give\n%q, want\n%q", got, want)
	}
}

// TestFolderRootsMergeDB lists two roots as one, measures a root inside another
// from the outer one, and never reads files under a root that was removed.
func TestFolderRootsMergeDB(t *testing.T) {
	f := newFolderFixture(t, "/one", "/deeper/two", "/one/Inner")
	f.add("/one/100%_Live/a.mkv", "a", "movie", "matched")
	f.add("/deeper/two/100%_Live/b.mkv", "b", "movie", "matched")
	f.add("/one/100 x Live/c.mkv", "c", "movie", "matched")
	f.add("/one/Inner/Night/d.mkv", "d", "movie", "matched")
	f.add("/one more/Removed/e.mkv", "e", "movie", "matched")
	f.flush()
	for folder, want := range map[string][]string{
		"": {"100 x Live", "100%_Live", "Inner"}, "100%_Live": {"a", "b"}, "Inner": {"Night"}, "Inner/Night": {"d"},
	} {
		if got := shownNames(f.level(folder, AccessFilter{}, 50)); !slices.Equal(got, want) {
			t.Errorf("%q lists %q, want %q", folder, got, want)
		}
	}
	for _, folder := range []string{"Removed", "../one more", "../one more/Removed", "Inner/", "/Inner", ".", "a\x00", "\xff"} {
		if _, _, err := f.repo.ListLibraryFolder(t.Context(), f.library, folder, AccessFilter{}, nil, 50); !errors.Is(err, ErrLibraryFolderNotFound) {
			t.Errorf("%q answers %v", folder, err)
		}
	}
}

// TestFolderPictureOnlyWithoutTitleLimitsDB stores pictures of a folder that
// every viewer sees. Any limit on titles must hide them, also where no title is
// hidden from the viewer.
func TestFolderPictureOnlyWithoutTitleLimitsDB(t *testing.T) {
	f := newFolderFixture(t, "/a", "/b")
	other := f.addLibrary()
	f.add("/b/Jazz/x.mkv", "x", "movie", "matched")
	f.add("/a/Jazz/y.mkv", "x", "movie", "matched")
	f.add("/a/Blues/z.mkv", "z", "movie", "matched")
	f.flush()
	f.exec(`UPDATE media_items SET advisory_age=8 WHERE content_id LIKE $1`, f.id+"%")
	f.exec(`INSERT INTO library_folder_pictures(media_folder_id,folder_path,picture_path) VALUES
		($1,$3||'/b/Jazz','from b'), ($1,$3||'/a/Jazz','from a'), ($1,$3||'/a/Blues',''), ($2,$3||'/a/Blues','from another library')`,
		f.library, other, "/"+f.id)
	limits := func(l access.MaturityLimits) AccessFilter { return AccessFilter{MaturityLimits: l} }
	for name, tc := range map[string]struct {
		filter AccessFilter
		want   string
	}{
		"no limit":       {AccessFilter{}, "from a"},
		"quality":        {AccessFilter{MaxPlaybackQuality: "1080p"}, "from a"},
		"library list":   {AccessFilter{AllowedLibraryIDs: []int{f.library}}, "from a"},
		"rating":         {limits(access.MaturityLimits{MaxContentRating: "R"}), ""},
		"unrated":        {limits(access.MaturityLimits{MaxContentRating: "R", AllowUnratedContent: true}), ""},
		"advisory age":   {limits(access.MaturityLimits{MaxAdvisoryAge: 17}), ""},
		"tag":            {limits(access.MaturityLimits{ExcludedTags: []string{"private"}}), ""},
		"allowed titles": {limits(access.MaturityLimits{MaxContentRating: "G", AllowedTitleIDs: []string{f.id + "-x", f.id + "-z"}}), ""},
		"type":           {AccessFilter{ExcludedMediaTypes: []string{"podcast"}}, ""},
		"hidden library": {AccessFilter{DisabledLibraryIDs: []int{other}}, ""},
	} {
		got := map[string]string{}
		for _, e := range f.level("", tc.filter, 1) {
			got[e.Name] = e.PicturePath
		}
		if len(got) != 2 || got["Jazz"] != tc.want || got["Blues"] != "" {
			t.Errorf("%s: pictures %q, want %q for Jazz only", name, got, tc.want)
		}
	}
}

// TestFolderTitlesThatReadTheSameDB: lessons matched by one movie.nfo are titles
// of one name and year. They show their file names, but not to a viewer who sees
// only one of them, and not a name an administrator locked.
func TestFolderTitlesThatReadTheSameDB(t *testing.T) {
	f := newFolderFixture(t, "")
	names := []string{"01 - Intro", "02 - Setup", "03 - Tools", "Other year", "Locked"}
	for i, name := range names {
		f.add("/Workshop (2019)/"+name+".mkv", fmt.Sprint(i), "movie", "matched")
	}
	f.flush()
	f.exec(`UPDATE media_items SET title='Workshop', sort_title=content_id, year=2019 WHERE content_id LIKE $1`, f.id+"%")
	f.exec(`UPDATE media_items SET year=2020 WHERE content_id=$1`, f.id+"-3")
	f.exec(`UPDATE media_items SET locked_fields=ARRAY[$2::int] WHERE content_id=$1`, f.id+"-4", fieldNameLocked)
	if got := shownNames(f.level("Workshop (2019)", AccessFilter{}, 50)); !slices.Equal(got, []string{"01 - Intro", "02 - Setup", "03 - Tools", "3", "4"}) {
		t.Errorf("titles of one name show %q", got)
	}
	f.exec(`UPDATE media_items SET content_rating_age=18 WHERE content_id = ANY($1)`, []string{f.id + "-1", f.id + "-2", f.id + "-4"})
	limited := AccessFilter{MaturityLimits: access.MaturityLimits{MaxContentRating: "PG-13"}}
	if got := shownNames(f.level("Workshop (2019)", limited, 50)); !slices.Equal(got, []string{"0", "3"}) {
		t.Errorf("a viewer who sees one of them reads %q", got)
	}
}

func TestFolderShownName(t *testing.T) {
	movie := folderVideo{id: 1, path: "/m/Talks/07 - Release.Name.mkv", titleID: "t", titleType: "movie", sortName: "Release"}
	for status, want := range map[string]string{"pending": "", "matched": "", "": "", "unmatched": "07 - Release.Name", "ambiguous": "07 - Release.Name"} {
		video := movie
		video.status = status
		if got := groupFolderVideos([]folderVideo{video}, []string{"/m"}); got[0].Name != want {
			t.Errorf("status %q shows %q, want %q", status, got[0].Name, want)
		}
	}
	locked := movie
	locked.status, locked.nameLocked = "unmatched", true
	if got := groupFolderVideos([]folderVideo{locked}, []string{"/m"}); got[0].Name != "" {
		t.Errorf("a locked title shows %q", got[0].Name)
	}
	lesson := movie
	lesson.titleType, lesson.status, lesson.nameLocked = "series", "matched", true
	if got := groupFolderVideos([]folderVideo{lesson}, []string{"/m"}); got[0].Kind != LibraryFolderEntryFile || got[0].Name != "07 - Release.Name" {
		t.Errorf("a series file without an episode shows %+v", got[0])
	}
}

// TestFolderFilesThatFitTheirTitle lists two files of one title in its folder:
// copies share the title's entry, different videos get one each. A long title
// must not hide a lesson's number.
func TestFolderFilesThatFitTheirTitle(t *testing.T) {
	for _, title := range []string{"Workshop", "Woodwork Joints for Complete Beginners Course"} {
		for names, want := range map[[2]string]int{
			{title + " 1", title + " 2"}:                 2,
			{"01 - Intro", "02 - Setup"}:                 2,
			{title + " - 01 Intro", title + " - 02 Set"}: 2,
			{title, title + " Extended"}:                 1,
			{title + " 1080p", title + " 2160p"}:         1,
		} {
			var videos []folderVideo
			for i, name := range names {
				videos = append(videos, folderVideo{id: i + 1, path: "/m/" + title + " (2019)/" + name + ".mkv", titleID: "t", titleType: "movie"})
			}
			if got := groupFolderVideos(videos, []string{"/m"}); len(got) != want {
				t.Errorf("%q make %d entries, want %d", names, len(got), want)
			}
		}
	}
}
