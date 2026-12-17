package handlers

import (
	"context"
	"testing"

	"github.com/Silo-Server/silo-server/internal/userstore"
)

// StoreProviderAvatar fills an empty primary profile and never replaces an
// avatar that is there: a preset, an upload, or the one a first call stored.
func TestStoreProviderAvatarOnlyFillsAnEmptyPrimaryProfileDB(t *testing.T) {
	for _, backend := range []string{"postgres", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			w := newAvdbEnv(t).world(backend, 0, 0)
			ctx := context.Background()

			// A new account: the primary profile has none, a second profile
			// is not the one that is filled.
			fresh := w.account("provider-fresh", "main", "kid")
			if free, err := w.h.PrimaryProfileLacksAvatar(ctx, fresh); err != nil || !free {
				t.Fatalf("PrimaryProfileLacksAvatar = %v, %v; want true", free, err)
			}
			stored, err := w.h.StoreProviderAvatar(ctx, fresh, avdbPNG(10))
			if err != nil || !stored {
				t.Fatalf("StoreProviderAvatar = %v, %v; want stored", stored, err)
			}
			if got := w.profile(fresh, "main").Avatar; !userstore.IsUploadedAvatarRef(got) {
				t.Fatalf("primary avatar = %q, want an upload", got)
			}
			if got := w.profile(fresh, "kid").Avatar; got != "" {
				t.Fatalf("second profile avatar = %q, want none", got)
			}
			if w.profile(fresh, "main").AvatarSourceSHA256 == "" {
				t.Fatal("the stored picture has no source hash")
			}

			// A later sign-in finds the picture there and changes nothing.
			before := w.profile(fresh, "main").Avatar
			if free, err := w.h.PrimaryProfileLacksAvatar(ctx, fresh); err != nil || free {
				t.Fatalf("PrimaryProfileLacksAvatar after a picture = %v, %v; want false", free, err)
			}
			if stored, err := w.h.StoreProviderAvatar(ctx, fresh, avdbPNG(200)); err != nil || stored {
				t.Fatalf("second StoreProviderAvatar = %v, %v; want kept", stored, err)
			}
			if got := w.profile(fresh, "main").Avatar; got != before {
				t.Fatalf("avatar changed from %q to %q", before, got)
			}

			// A preset the person chose stays.
			preset := w.account("provider-preset", "main")
			if err := w.setPreset(ctx, "provider-preset", preset, "main"); err != nil {
				t.Fatal(err)
			}
			if stored, err := w.h.StoreProviderAvatar(ctx, preset, avdbPNG(30)); err != nil || stored {
				t.Fatalf("StoreProviderAvatar over a preset = %v, %v; want kept", stored, err)
			}
			if got := w.profile(preset, "main").Avatar; got != "preset:avatar-1" {
				t.Fatalf("preset avatar = %q", got)
			}

			// An upload the person made stays.
			uploaded := w.account("provider-upload", "main")
			if _, err := w.upload(ctx, "provider-upload", uploaded, "main", 40); err != nil {
				t.Fatal(err)
			}
			mine := w.profile(uploaded, "main").Avatar
			if stored, err := w.h.StoreProviderAvatar(ctx, uploaded, avdbPNG(50)); err != nil || stored {
				t.Fatalf("StoreProviderAvatar over an upload = %v, %v; want kept", stored, err)
			}
			if got := w.profile(uploaded, "main").Avatar; got != mine {
				t.Fatalf("upload changed from %q to %q", mine, got)
			}

			// Bytes that are not an image are refused and leave no avatar.
			plain := w.account("provider-bad", "main")
			if stored, err := w.h.StoreProviderAvatar(ctx, plain, []byte("<html>not an image</html>")); err == nil || stored {
				t.Fatalf("StoreProviderAvatar of a non-image = %v, %v; want an error", stored, err)
			}
			if got := w.profile(plain, "main").Avatar; got != "" {
				t.Fatalf("avatar after a refused picture = %q", got)
			}
		})
	}
}
