package catalog

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Silo-Server/silo-server/internal/database"
	"github.com/Silo-Server/silo-server/internal/fspath"
	"github.com/Silo-Server/silo-server/internal/librarykind"
	"github.com/Silo-Server/silo-server/internal/naming"
	"github.com/Silo-Server/silo-server/internal/naturalorder"
	"github.com/Silo-Server/silo-server/internal/pathscope"
)

// ErrLibraryFolderNotFound covers a folder that does not exist and one that
// holds nothing the viewer may see: a caller must not tell them apart.
var ErrLibraryFolderNotFound = errors.New("library folder not found")

// LibraryTypeSupportsFolders reports whether a library of this type can be
// browsed by folder: the ones that hold movies or series.
func LibraryTypeSupportsFolders(libraryType string) bool {
	return librarykind.IsMovie(libraryType) || librarykind.IsTV(libraryType) || librarykind.IsMixed(libraryType)
}

// Kinds of a LibraryFolderEntry.
const (
	LibraryFolderEntryFolder = "folder"
	LibraryFolderEntryTitle  = "title"
	// LibraryFolderEntryFile is a video its title's page cannot tell apart from
	// the title's other videos.
	LibraryFolderEntryFile  = "file"
	LibraryFolderEntryExtra = "extra"
)

// maxFolderSortName bounds a sort name, and with it a page cursor.
const maxFolderSortName = 255

// LibraryFolderEntry is one entry of a folder level.
type LibraryFolderEntry struct {
	Kind string
	// Name is what the viewer reads: a folder's name on disk, or a file name
	// without extension. It is empty when the title or extra names itself.
	Name string
	// Path locates a folder below the library's roots.
	Path string
	// ContentID is the title, episode or extra, or the title of a file entry.
	// For a folder it is the first visible title below, in path order.
	ContentID string
	// FileID and DurationSeconds are set on a file entry.
	FileID          int
	DurationSeconds int
	// FileCount counts the visible files below a folder, or a title's visible
	// files directly in this one.
	FileCount int
	// PicturePath is the stored copy of a folder's own picture, "" when it has
	// none or the viewer may not be shown it (folderSource.ownPictures).
	PicturePath      string
	PictureThumbhash string

	position LibraryFolderPosition
}

// LibraryFolderPosition is an entry's place in its level. It holds only names
// and IDs the viewer was shown.
type LibraryFolderPosition struct {
	Folder bool
	Name   string
	Tie    string
}

func (p LibraryFolderPosition) compare(q LibraryFolderPosition) int {
	if p.Folder != q.Folder && p.Folder {
		return -1
	} else if p.Folder != q.Folder {
		return 1
	}
	return cmp.Or(naturalorder.Compare(p.Name, q.Name), strings.Compare(p.Tie, q.Tie))
}

// ListLibraryFolder returns up to limit entries of one folder level after a
// position, and the position to continue from when there are more. limit must be
// at least 1. folder is a path below the library's roots, "" for the top level,
// where all roots appear as one.
func (r *FolderRepository) ListLibraryFolder(ctx context.Context, libraryID int, folder string, filter AccessFilter, after *LibraryFolderPosition, limit int) ([]LibraryFolderEntry, *LibraryFolderPosition, error) {
	if _, none := filter.LibraryScope([]int{libraryID}); none || !validFolderPath(folder) {
		return nil, nil, ErrLibraryFolderNotFound
	}
	roots, err := r.outerRoots(ctx, libraryID)
	if err != nil {
		return nil, nil, err
	}
	source := newFolderSource(libraryID, folder, roots, filter)
	page := folderPage{after: after, size: limit + 1}
	if after == nil || after.Folder {
		if err := r.folders(ctx, source, &page); err != nil {
			return nil, nil, err
		}
	}
	// Folders come first, so a page they fill needs no videos.
	if page.trim(); len(page.entries) <= limit {
		if err := r.videos(ctx, source, roots, &page); err != nil {
			return nil, nil, err
		}
		page.trim()
	}
	entries := page.entries
	if len(entries) == 0 && folder != "" && after == nil {
		return nil, nil, ErrLibraryFolderNotFound
	}
	for i := range entries {
		if entries[i].Kind == LibraryFolderEntryFolder {
			entries[i].Path = path.Join(folder, entries[i].position.Tie)
		}
	}
	var next *LibraryFolderPosition
	if len(entries) > limit {
		entries, next = entries[:limit], &entries[limit-1].position
	}
	if source.ownPictures {
		if err := r.folderPictures(ctx, libraryID, roots, entries); err != nil {
			return nil, nil, err
		}
	}
	return entries, next, nil
}

// folderPictures sets the folder entries' own pictures. Of a folder that lies
// under several roots, the picture with the smallest path is shown.
func (r *FolderRepository) folderPictures(ctx context.Context, libraryID int, roots []string, entries []LibraryFolderEntry) error {
	at := map[string]int{}
	var folders []string
	for i, e := range entries {
		if e.Kind != LibraryFolderEntryFolder {
			continue
		}
		for _, root := range roots {
			folder := path.Join(root, e.Path)
			at[folder], folders = i, append(folders, folder)
		}
	}
	if len(folders) == 0 {
		return nil
	}
	rows, err := r.pool.Query(ctx, `SELECT folder_path, picture_path, picture_thumbhash FROM library_folder_pictures
		WHERE media_folder_id = $1 AND folder_path = ANY($2) AND picture_path <> ''
		ORDER BY folder_path COLLATE "C" DESC`, libraryID, folders)
	if err != nil {
		return fmt.Errorf("querying folder pictures: %w", err)
	}
	var folder, picture, thumbhash string
	if _, err := pgx.ForEachRow(rows, []any{&folder, &picture, &thumbhash}, func() error {
		e := &entries[at[folder]]
		e.PicturePath, e.PictureThumbhash = picture, thumbhash
		return nil
	}); err != nil {
		return fmt.Errorf("reading folder pictures: %w", err)
	}
	return rows.Err()
}

// validFolderPath refuses anything but a plain relative path: ".." would leave
// the library's roots, and PostgreSQL rejects the rest.
func validFolderPath(folder string) bool {
	return folder == "" ||
		path.Clean("/"+folder) == "/"+folder && utf8.ValidString(folder) && !strings.ContainsRune(folder, 0)
}

// folderPage keeps the first size entries that follow after. It never holds or
// sorts a whole level: a movie library can have 100,000 folders at the top.
type folderPage struct {
	after   *LibraryFolderPosition
	size    int
	entries []LibraryFolderEntry
	full    bool // the last trim left size entries, so later ones must beat them
}

func (p *folderPage) add(e LibraryFolderEntry) {
	if p.full && e.position.compare(p.entries[p.size-1].position) > 0 ||
		p.after != nil && e.position.compare(*p.after) <= 0 {
		return
	}
	if p.entries = append(p.entries, e); len(p.entries) >= 4*p.size {
		p.trim()
	}
}

func (p *folderPage) trim() {
	slices.SortFunc(p.entries, func(a, b LibraryFolderEntry) int { return a.position.compare(b.position) })
	p.entries = p.entries[:min(p.size, len(p.entries))]
	p.full = len(p.entries) == p.size
}

// outerRoots returns the library's current roots without those inside another.
func (r *FolderRepository) outerRoots(ctx context.Context, libraryID int) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT path FROM media_folder_paths p WHERE media_folder_id = $1 AND NOT EXISTS (
		SELECT 1 FROM media_folder_paths o
		WHERE o.media_folder_id = $1 AND o.path <> p.path AND starts_with(p.path, rtrim(o.path, '/') || '/'))`, libraryID)
	if err != nil {
		return nil, fmt.Errorf("querying library roots: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// folderSource reads the present files below one folder that the viewer may see.
// Names, counts, covers and paging all go through it.
type folderSource struct {
	// name is the folder or file directly in this folder that the path runs
	// through, inside what follows it ("" for a file), title the title's ID.
	name, inside, title string
	from, where         string
	// titles joins the title's row (mi). limited is set when where reads it.
	titles  string
	limited bool
	// ownPictures is false for a viewer with any limit on titles. A folder's
	// picture can be the poster of a title hidden from them, and nothing in the
	// catalog says so, least of all once that title's files are gone.
	ownPictures bool
	args        []any
}

func newFolderSource(libraryID int, folder string, roots []string, filter AccessFilter) folderSource {
	s := folderSource{title: "COALESCE(e.series_id, x.parent_id, mf.content_id)", args: []any{libraryID}}
	s.titles = " JOIN media_items mi ON mi.content_id = " + s.title
	ranges, depth, first := []string{matchNothingSQL}, "0", 0 // a library may have no roots
	for i, root := range roots {
		lower, upper := pathscope.DescendantRange(path.Join(root, folder))
		n := len(s.args)
		ranges = append(ranges, fmt.Sprintf("(mf.file_path ~>=~ $%d AND mf.file_path ~<~ $%d)", n+1, n+2))
		s.args = append(s.args, lower, upper)
		// Roots do not overlap, so a file adds at most its own root's difference
		// from the first. Roots of one depth, the usual case, cost nothing per row.
		if own := strings.Count(lower, "/"); i == 0 {
			first, depth = own, strconv.Itoa(own)
		} else if own != first {
			depth += fmt.Sprintf(" + starts_with(mf.file_path, $%d)::int * (%d)", n+1, own-first)
		}
	}
	s.name = `split_part(mf.file_path COLLATE "C", '/', 1 + ` + depth + ")"
	s.inside = "split_part(mf.file_path, '/', 2 + " + depth + ")"
	conditions, args := MediaFileAccessSQL("mf", filter, s.args)
	next := len(args) + 1
	// An episode without a card must not be counted either, so it passes the
	// tests episodeCatalogBaseRelation and the card read make. They are joins: as
	// a filter on the file, PostgreSQL would answer them outside a parallel plan.
	var shown []string
	if filter.AllowedLibraryIDs == nil { // an allowed library implies one
		shown = append(shown, episodeCatalogActiveLibraryExists)
	}
	appendEpisodeFileLibraryAccess("e.content_id", filter, &shown, &args, &next)
	s.from = ` FROM media_files mf
		LEFT JOIN (SELECT e.content_id, e.series_id, e.season_number, e.episode_number, e.locked_fields
			FROM episodes e WHERE ` + strings.Join(shown, " AND ") + `) e ON e.content_id = mf.episode_id
		LEFT JOIN media_items si ON si.content_id = e.series_id AND si.type = 'series'
		LEFT JOIN media_extras x ON x.content_id = mf.extra_id`
	conditions = append(conditions, "(mf.episode_id IS NULL OR si.content_id IS NOT NULL)")
	// Requiring a library also hides a file without a title from everyone.
	appendListedLibraryAccessConditions(s.title, filter, &conditions, &args, &next)
	withoutTitles := len(conditions)
	applyAccessFilter("mi", filter, &conditions, &args, &next)
	s.limited, s.args = len(conditions) > withoutTitles, args
	s.ownPictures = !s.limited && len(filter.DisabledLibraryIDs) == 0
	s.where = ` WHERE mf.media_folder_id = $1 AND mf.missing_since IS NULL
		AND (` + strings.Join(ranges, " OR ") + `)
		AND ` + strings.Join(conditions, " AND ")
	return s
}

func (r *FolderRepository) folders(ctx context.Context, source folderSource, page *folderPage) error {
	from := source.from
	if source.limited {
		from += source.titles
	}
	rows, err := r.pool.Query(ctx, "SELECT "+source.name+`, count(*), (min(ARRAY[mf.file_path COLLATE "C", `+source.title+"]))[2]"+
		from+source.where+" AND "+source.inside+" <> '' GROUP BY 1", database.PlanPerRunArgs(r.pool, source.args)...)
	if err != nil {
		return fmt.Errorf("querying library folders: %w", err)
	}
	var name, title string
	var count int
	if _, err := pgx.ForEachRow(rows, []any{&name, &count, &title}, func() error {
		shown := fspath.Display(name)
		page.add(LibraryFolderEntry{
			Kind: LibraryFolderEntryFolder, Name: shown, ContentID: title, FileCount: count,
			position: LibraryFolderPosition{Folder: true, Name: cutSortName(shown), Tie: name},
		})
		return nil
	}); err != nil {
		return fmt.Errorf("reading library folders: %w", err)
	}
	return rows.Err()
}

// folderVideo is one visible file directly in the listed folder.
type folderVideo struct {
	id, duration            int
	path, root              string
	titleID, episode, extra string
	titleType, status       string
	sortName, shownTitle    string
	nameLocked, partOfMovie bool
}

// unmatched reports whether the title's name is only a guess from the path.
func (v folderVideo) unmatched() bool {
	return (v.status == "unmatched" || v.status == "ambiguous") && !v.nameLocked
}

func (r *FolderRepository) videos(ctx context.Context, source folderSource, roots []string, page *folderPage) error {
	rows, err := r.pool.Query(ctx, `SELECT mf.id, COALESCE(mf.duration, 0), mf.file_path,
			COALESCE(NULLIF(mf.observed_root_path, ''), mf.canonical_root_path, ''),
			mi.content_id, COALESCE(e.content_id, ''), COALESCE(x.content_id, ''), mi.type, mi.status,
			CASE WHEN x.content_id IS NOT NULL THEN COALESCE(NULLIF(x.title, ''), x.kind)
				ELSE COALESCE(NULLIF(BTRIM(mi.sort_title), ''), mi.title)
					|| COALESCE(' ' || e.season_number || ' ' || e.episode_number, '') END,
			mi.title || ' ' || COALESCE(mi.year, 0),
			`+strconv.Itoa(fieldNameLocked)+` = ANY(COALESCE(e.locked_fields, mi.locked_fields)),
			COALESCE(mf.presentation_part_total, 1) > 1`+source.from+source.titles+source.where+`
			  AND `+source.inside+` = ''
			ORDER BY mf.file_path COLLATE "C"`, database.PlanPerRunArgs(r.pool, source.args)...)
	if err != nil {
		return fmt.Errorf("querying folder videos: %w", err)
	}
	videos, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (folderVideo, error) {
		var v folderVideo
		err := row.Scan(&v.id, &v.duration, &v.path, &v.root, &v.titleID, &v.episode, &v.extra, &v.titleType, &v.status, &v.sortName, &v.shownTitle, &v.nameLocked, &v.partOfMovie)
		return v, err
	})
	if err != nil {
		return fmt.Errorf("reading folder videos: %w", err)
	}
	for _, e := range groupFolderVideos(videos, roots) {
		page.add(e)
	}
	return nil
}

// groupFolderVideos makes one entry per episode, extra or title, and a file
// entry for each video that would be lost inside its title. Titles that read the
// same are told apart by their file names. Videos arrive in path order.
func groupFolderVideos(videos []folderVideo, roots []string) []LibraryFolderEntry {
	perTitle, titleOf, alike := map[string]int{}, map[string]string{}, map[string]bool{}
	for _, v := range videos {
		if v.episode != "" || v.extra != "" {
			continue
		}
		perTitle[v.titleID]++
		if !v.unmatched() {
			// Lessons matched by one movie.nfo are titles that read the same.
			if other, seen := titleOf[v.shownTitle]; seen && other != v.titleID {
				alike[v.shownTitle] = true
			}
			titleOf[v.shownTitle] = v.titleID
		}
	}
	entries := make([]LibraryFolderEntry, 0, len(videos))
	byID := make(map[string]int, len(videos))
	for _, v := range videos {
		fileName := strings.TrimSuffix(path.Base(v.path), path.Ext(v.path))
		entry := LibraryFolderEntry{Kind: LibraryFolderEntryTitle, ContentID: cmp.Or(v.extra, v.episode, v.titleID), FileCount: 1}
		id := entry.ContentID
		switch {
		case v.extra != "":
			entry.Kind = LibraryFolderEntryExtra
		case v.episode == "" && (v.titleType == "series" ||
			perTitle[v.titleID] > 1 && !v.partOfMovie && !fileFitsTitleFolder(v, roots)):
			entry.Kind, entry.FileID, entry.DurationSeconds = LibraryFolderEntryFile, v.id, v.duration
			entry.Name, id = fspath.Display(fileName), strconv.Itoa(v.id)
		case v.unmatched(), v.episode == "" && alike[v.shownTitle] && !v.nameLocked:
			entry.Name = fspath.Display(fileName)
		}
		id = entry.Kind + ":" + id
		if at, seen := byID[id]; seen {
			entries[at].FileCount++
			continue
		}
		byID[id] = len(entries)
		entry.position = LibraryFolderPosition{Name: cutSortName(cmp.Or(entry.Name, v.sortName)), Tie: id}
		entries = append(entries, entry)
	}
	return entries
}

// fileFitsTitleFolder reports whether a movie file's name agrees with its
// Title (Year) folder. The scanner files every video of such a folder under one
// title, so names that disagree are the only sign of different videos.
func fileFitsTitleFolder(v folderVideo, roots []string) bool {
	const movie = "movie"
	at := naming.ResolvePathContext(v.path, movie, roots...)
	assignment := naming.RootAssignment{
		RootPath: cmp.Or(v.root, at.RootPath), LibraryRootPath: at.LibraryRootPath, InferredType: movie, Title: at.Title, Year: at.Year,
	}
	// A name with neither a year nor a release tag, such as "01 - Intro", gives
	// no stem title and so no reason until a year marks where its title ends.
	ext := path.Ext(v.path)
	for _, file := range []string{v.path, strings.TrimSuffix(v.path, ext) + " (2000)" + ext} {
		var evidence struct {
			StemTitle string   `json:"stem_title"`
			Reasons   []string `json:"reasons"`
		}
		if json.Unmarshal(naming.InferGroupIdentity(file, movie, assignment).EvidenceJSON, &evidence) != nil ||
			slices.ContainsFunc(evidence.Reasons, func(reason string) bool {
				return reason == "undated_title_resolved_by_folder" || strings.HasPrefix(reason, "unrelated_title")
			}) {
			return false
		}
		if evidence.StemTitle != "" {
			break
		}
	}
	return true
}

func cutSortName(name string) string {
	if len(name) <= maxFolderSortName {
		return name
	}
	return strings.ToValidUTF8(name[:maxFolderSortName], "")
}
