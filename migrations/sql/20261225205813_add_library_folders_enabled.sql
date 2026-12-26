-- +goose Up
-- Whether viewers can browse the library by the folders its files lie in, which
-- shows them folder names and some file names. Off by default.
ALTER TABLE public.media_folders
    ADD COLUMN folders_enabled boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE public.media_folders DROP COLUMN IF EXISTS folders_enabled;
