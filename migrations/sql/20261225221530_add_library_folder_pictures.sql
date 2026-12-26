-- The picture a library folder holds (poster, folder, cover or default), copied
-- into the image store by a scan of a library with folders_enabled, for browsing
-- by folder. folder_path is the folder's path on disk, so two roots that hold the
-- same folder keep a picture each; it is never sent to a client. picture_path is
-- the cached copy, empty when the image cannot be decoded. picture_source names
-- the image with its size and modification time, so a scan reads it again only
-- when it changed.
--
-- The revision GC's reference check covers picture_path (artworkSweepSurfaces);
-- the next migration indexes it. The triggers queue a replaced or deleted picture
-- for collection, as for the images of local extras.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE library_folder_pictures (
    media_folder_id   INTEGER NOT NULL REFERENCES media_folders(id) ON DELETE CASCADE,
    folder_path       TEXT NOT NULL,
    picture_path      TEXT NOT NULL DEFAULT '',
    picture_source    TEXT NOT NULL DEFAULT '',
    picture_thumbhash TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (media_folder_id, folder_path)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_folder_pictures_artwork_revision_gc_update
AFTER UPDATE OF picture_path ON public.library_folder_pictures
FOR EACH ROW
WHEN (OLD.picture_path IS DISTINCT FROM NEW.picture_path)
EXECUTE FUNCTION public.queue_displaced_artwork_revision('picture_path', 'poster');
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_folder_pictures_artwork_revision_gc_delete
AFTER DELETE ON public.library_folder_pictures
FOR EACH ROW EXECUTE FUNCTION public.queue_displaced_artwork_revision('picture_path', 'poster');
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS library_folder_pictures;
-- +goose StatementEnd
