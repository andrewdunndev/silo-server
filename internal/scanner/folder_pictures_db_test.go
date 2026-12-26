package scanner

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Silo-Server/silo-server/internal/imageutil"
)

// recordingPictureCacher "stores" a picture as its own bytes and records each.
type recordingPictureCacher struct {
	scannerImageCacher
	mu   sync.Mutex
	read []string
}

func (c *recordingPictureCacher) CacheFolderPicture(_ context.Context, data []byte) (string, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read = append(c.read, string(data))
	switch string(data) {
	case "broken":
		return "", "", imageutil.ErrInvalidImage
	case "store is down":
		return "", "", errors.New("image store unavailable")
	}
	return string(data), "", nil
}

// TestSyncFolderPicturesDB follows the folder pictures of a library with two
// roots through full and subtree scans.
func TestSyncFolderPicturesDB(t *testing.T) {
	const live = "Rock/Live"
	lib := newBatchedScanLibrary(t, newScannerTestPool(t), "movies",
		[]string{"a/Jazz/One (2001).mkv", "a/" + live + "/Two (2002).mkv", "b/Jazz/Three (2003).mkv"}, 1)
	cacher := &recordingPictureCacher{}
	lib.scanner.SetImageCacher(cacher)
	a, b := filepath.Join(lib.root, "a"), filepath.Join(lib.root, "b")
	lib.folder.Paths, lib.folder.FoldersEnabled = []string{a, b}, false
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := lib.pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO media_folder_paths(media_folder_id,path) SELECT $1, unnest($2::text[])`, lib.folder.ID, lib.folder.Paths)
	// check scans a subtree, or everything for "", and compares the stored
	// pictures and how many the scan read.
	check := func(step, subtree string, read int, want map[string]string) {
		t.Helper()
		cacher.read = nil
		if subtree == "" {
			lib.scan(step)
		} else if _, err := lib.scanner.ScanSubtree(t.Context(), lib.folder, filepath.Join(lib.root, subtree)); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		got := map[string]string{}
		for _, line := range lib.lines(step, `SELECT folder_path || '=' || picture_path FROM library_folder_pictures WHERE media_folder_id = $1`) {
			folder, picture, _ := strings.Cut(strings.TrimPrefix(line, "<root>/"), "=")
			got[folder] = picture
		}
		if !maps.Equal(got, want) || len(cacher.read) != read {
			t.Fatalf("%s: stored %v after reading %q, want %v after reading %d", step, got, cacher.read, want, read)
		}
	}
	write := func(file, picture string) { t.Helper(); writeTestFile(t, filepath.Join(lib.root, file), picture) }

	write("a/poster.jpg", "root")
	write("a/Jazz/Folder.JPG", "jazz a")
	write("a/Jazz/cover.png", "second choice")
	write("b/Jazz/folder.jpg", "jazz b")
	write("a/"+live+"/poster.png", "live")
	write("a/Pictures only/default.webp", "no video")
	write("a/Damaged/cover.jpg", "broken")
	write("a/Linked/other.jpg", "behind a link")
	do(os.Symlink("other.jpg", filepath.Join(a, "Linked/folder.jpg")))
	check("switch off", "", 0, map[string]string{})
	lib.folder.FoldersEnabled = true
	want := map[string]string{"a/Jazz": "jazz a", "b/Jazz": "jazz b", "a/" + live: "live", "a/Pictures only": "no video", "a/Damaged": ""}
	check("new", "", 5, want)
	check("unchanged", "", 0, want)
	write("a/Busy/cover.jpg", "store is down")
	check("picture that could not be stored", "", 1, want)
	check("is tried again", "", 1, want)
	do(os.RemoveAll(filepath.Join(a, "Busy")))

	write("a/Jazz/Folder.JPG", "jazz a, replaced")
	do(os.Remove(filepath.Join(b, "Jazz/folder.jpg")))
	want["a/Jazz"] = "jazz a, replaced"
	check("subtree scan leaves other folders alone", "a/Jazz", 1, want)
	delete(want, "b/Jazz")
	check("removed picture", "", 0, want)
	write("b/Jazz/folder.jpg", "jazz b")
	want["b/Jazz"] = "jazz b"
	check("picture is back", "b/Jazz", 1, want)
	do(os.RemoveAll(filepath.Join(a, "Pictures only")))
	delete(want, "a/Pictures only")
	check("removed folder", "", 0, want)

	if os.Geteuid() != 0 { // Permission bits do not stop root.
		do(os.Chmod(filepath.Join(a, "Rock"), 0))
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(a, "Rock"), 0o755) })
		check("unreadable folder", "", 0, want)
		check("unreadable folder in a subtree scan", "a/Rock", 0, want)
		do(os.Chmod(filepath.Join(a, "Rock"), 0o755))
	}
	away := filepath.Join(lib.root, "away")
	do(os.Rename(b, away))
	check("unreachable root", "", 0, want)
	do(os.Mkdir(b, 0o755))
	check("suspect empty root", "", 0, want)
	do(os.Remove(b))
	do(os.Rename(a, filepath.Join(lib.root, "away too")))
	check("every root unreachable", "", 0, want)
	do(os.Rename(filepath.Join(lib.root, "away too"), a))
	do(os.Rename(away, b))

	// The library's paths change while a scan that loaded the old ones runs.
	lib.folder.Paths = []string{a}
	check("root missing from an outdated scan", "", 0, want)
	exec(`DELETE FROM media_folder_paths WHERE media_folder_id=$1 AND path=$2`, lib.folder.ID, b)
	do(os.Rename(a, away))
	check("root taken out while the other is unreachable", "", 0, want)
	do(os.Rename(away, a))
	delete(want, "b/Jazz")
	check("root taken out of the library", "", 0, want)
}
