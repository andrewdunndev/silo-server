package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"runtime/debug"
	"time"

	"github.com/Silo-Server/silo-server/internal/imagecache"
	"github.com/Silo-Server/silo-server/internal/logredact"
	"github.com/Silo-Server/silo-server/internal/userstore"
)

// providerPictureTimeout bounds one adoption: the guarded download (its own
// 30 s limit) plus resizing and the avatar writes.
const providerPictureTimeout = time.Minute

// ProviderPictureFetcher downloads the picture an external sign-in provider
// reported. *imagecache.RemoteFetcher implements it: public addresses only
// (netguard), a size cap, and the type read from the bytes.
type ProviderPictureFetcher interface {
	Fetch(ctx context.Context, key, rawURL string) (imagecache.RemoteImage, error)
}

// providerAvatars is the avatar side of the sync, implemented by
// *ProfileHandler.
type providerAvatars interface {
	PrimaryProfileLacksAvatar(ctx context.Context, userID int) (bool, error)
	StoreProviderAvatar(ctx context.Context, userID int, data []byte) (bool, error)
}

// ProviderPictures adopts the picture an external sign-in provider reported
// as the account's primary profile avatar, once, and only while that profile
// has none. The URL is fetched on the server and stored through the avatar
// upload path; it is never kept or served, so a client never requests the
// provider's image host.
type ProviderPictures struct {
	avatars providerAvatars
	fetcher ProviderPictureFetcher
}

// NewProviderPictures wires the sync over profiles' avatar store and fetcher.
func NewProviderPictures(profiles *ProfileHandler, fetcher ProviderPictureFetcher) *ProviderPictures {
	return &ProviderPictures{avatars: profiles, fetcher: fetcher}
}

// Sync adopts pictureURL for userID in the background, so a slow or dead
// image host never holds a sign-in, and never fails it: every outcome is a
// log line. The request's cancellation does not stop it.
func (p *ProviderPictures) Sync(ctx context.Context, userID int, pictureURL string) {
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				slog.ErrorContext(ctx, "provider picture sync panicked", "component", "auth", "user_id", userID,
					"panic", logredact.SanitizeText(fmt.Sprint(rec)), "stack", string(debug.Stack()))
			}
		}()
		ctx, cancel := context.WithTimeout(ctx, providerPictureTimeout)
		defer cancel()
		p.adopt(ctx, userID, pictureURL)
	}()
}

// adopt is Sync's work, run in the caller's goroutine.
func (p *ProviderPictures) adopt(ctx context.Context, userID int, pictureURL string) {
	free, err := p.avatars.PrimaryProfileLacksAvatar(ctx, userID)
	if err != nil {
		slog.WarnContext(ctx, "provider picture skipped: reading the primary profile failed", "component", "auth", "user_id", userID, "error", err)
		return
	}
	if !free {
		return
	}
	image, err := p.fetcher.Fetch(ctx, fmt.Sprintf("provider-picture:%d", userID), pictureURL)
	if err != nil {
		// A transport error quotes the URL it requested, and a provider's
		// picture URL can carry a token: log the cause alone.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		slog.InfoContext(ctx, "provider picture not fetched", "component", "auth", "user_id", userID, "error", logredact.ErrorText(err))
		return
	}
	if posterExtension(image.ContentType) == "" {
		slog.InfoContext(ctx, "provider picture not adopted: unsupported image type", "component", "auth", "user_id", userID, "content_type", image.ContentType)
		return
	}
	stored, err := p.avatars.StoreProviderAvatar(ctx, userID, image.Data)
	if err != nil {
		slog.WarnContext(ctx, "provider picture not stored", "component", "auth", "user_id", userID, "error", err)
		return
	}
	if stored {
		slog.InfoContext(ctx, "provider picture adopted as the primary profile avatar", "component", "auth", "user_id", userID)
	}
}

// primaryProfile returns the account's primary profile, nil when it has none.
func primaryProfile(ctx context.Context, store userstore.UserStore) (*userstore.Profile, error) {
	profiles, err := store.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		if profiles[i].IsPrimary {
			return &profiles[i], nil
		}
	}
	return nil, nil //nolint:nilnil // an account may have no primary profile; callers treat that as nothing to do
}

// PrimaryProfileLacksAvatar reports whether the account has a primary
// profile with no avatar, and avatar uploads are available. It is a cheap
// look before a picture is downloaded; StoreProviderAvatar decides again
// under the avatar lock.
func (h *ProfileHandler) PrimaryProfileLacksAvatar(ctx context.Context, userID int) (bool, error) {
	if !h.Avatars.Enabled() {
		return false, nil
	}
	store, err := h.storeProvider.ForUser(ctx, userID)
	if err != nil {
		return false, err
	}
	profile, err := primaryProfile(ctx, store)
	if err != nil || profile == nil {
		return false, err
	}
	return profile.Avatar == "", nil
}

// StoreProviderAvatar stores data, an image a sign-in provider supplied, as
// the avatar of the account's primary profile, unless that profile has an
// avatar by the time the avatar lock is held (a preset, an upload, or one
// another sign-in just stored). It reports whether it stored the picture.
// There is no household check: the person signing in is the account's own.
func (h *ProfileHandler) StoreProviderAvatar(ctx context.Context, userID int, data []byte) (bool, error) {
	if !h.Avatars.Enabled() {
		return false, nil
	}
	store, err := h.storeProvider.ForUser(ctx, userID)
	if err != nil {
		return false, err
	}
	profile, err := primaryProfile(ctx, store)
	if err != nil || profile == nil {
		return false, err
	}
	sum := sha256.Sum256(data)
	err = h.storeAvatar(ctx, store, userID, profile.ID, data, hex.EncodeToString(sum[:]), true)
	if errors.Is(err, errAvatarKept) {
		return false, nil
	}
	return err == nil, err
}
