-- +goose NO TRANSACTION
-- +goose Up
-- The artwork revision GC and storage sweep check library_folder_pictures.picture_path
-- for references (artworkReferenceUnionSQL). Built like the index on
-- media_extras.still_path (20261019221900_index_media_extra_still_path.sql).
DROP INDEX CONCURRENTLY IF EXISTS public.idx_library_folder_pictures_picture_path_gc;
CREATE INDEX CONCURRENTLY idx_library_folder_pictures_picture_path_gc ON public.library_folder_pictures (picture_path) WHERE picture_path <> '';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS public.idx_library_folder_pictures_picture_path_gc;
