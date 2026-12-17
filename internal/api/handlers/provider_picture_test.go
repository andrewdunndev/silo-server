package handlers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Silo-Server/silo-server/internal/imagecache"
)

type fakePictureFetcher struct {
	image imagecache.RemoteImage
	err   error
	// release, when set, holds Fetch until it is closed.
	release chan struct{}
	mu      sync.Mutex
	keys    []string
	urls    []string
}

func (f *fakePictureFetcher) Fetch(_ context.Context, key, rawURL string) (imagecache.RemoteImage, error) {
	f.mu.Lock()
	f.keys, f.urls = append(f.keys, key), append(f.urls, rawURL)
	f.mu.Unlock()
	if f.release != nil {
		<-f.release
	}
	return f.image, f.err
}

func (f *fakePictureFetcher) fetches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.urls)
}

type fakeProviderAvatars struct {
	free     bool
	freeErr  error
	storeErr error
	stored   [][]byte
	done     chan struct{}
}

func (f *fakeProviderAvatars) PrimaryProfileLacksAvatar(context.Context, int) (bool, error) {
	return f.free, f.freeErr
}

func (f *fakeProviderAvatars) StoreProviderAvatar(_ context.Context, _ int, data []byte) (bool, error) {
	if f.storeErr != nil {
		return false, f.storeErr
	}
	f.stored = append(f.stored, data)
	if f.done != nil {
		close(f.done)
	}
	return true, nil
}

func pictureImage(contentType string) imagecache.RemoteImage {
	return imagecache.RemoteImage{Data: []byte("picture-bytes"), ContentType: contentType}
}

const providerPictureURL = "https://id.example.test/a.png?token=secret"

// A primary profile with no avatar takes the fetched picture, keyed by the
// account so the fetcher's memory is per account.
func TestProviderPictureAdoptedWhenProfileHasNone(t *testing.T) {
	for _, contentType := range []string{"image/jpeg", "image/png", "image/webp"} {
		avatars := &fakeProviderAvatars{free: true}
		fetcher := &fakePictureFetcher{image: pictureImage(contentType)}
		(&ProviderPictures{avatars: avatars, fetcher: fetcher}).adopt(t.Context(), 7, providerPictureURL)
		if len(avatars.stored) != 1 || !bytes.Equal(avatars.stored[0], []byte("picture-bytes")) {
			t.Fatalf("%s: stored = %q", contentType, avatars.stored)
		}
		if fetcher.keys[0] != "provider-picture:7" || fetcher.urls[0] != providerPictureURL {
			t.Fatalf("%s: fetched %q for %q", contentType, fetcher.urls, fetcher.keys)
		}
	}
}

// An avatar the person chose is untouched, and nothing is downloaded for it.
func TestProviderPictureLeavesAnExistingAvatar(t *testing.T) {
	avatars := &fakeProviderAvatars{free: false}
	fetcher := &fakePictureFetcher{image: pictureImage("image/png")}
	(&ProviderPictures{avatars: avatars, fetcher: fetcher}).adopt(t.Context(), 7, providerPictureURL)
	if fetcher.fetches() != 0 || len(avatars.stored) != 0 {
		t.Fatalf("fetches = %d, stored = %d", fetcher.fetches(), len(avatars.stored))
	}
}

// Whatever goes wrong, adoption stores nothing and leaves no log line with
// the picture URL, which can carry a token.
func TestProviderPictureFailuresStoreNothingAndHideTheURL(t *testing.T) {
	for _, tc := range []struct {
		name    string
		avatars *fakeProviderAvatars
		fetcher *fakePictureFetcher
	}{
		{"fetch failed", &fakeProviderAvatars{free: true}, &fakePictureFetcher{err: errors.New("http get: Get \"" + providerPictureURL + "\": connection refused")}},
		{"private address refused", &fakeProviderAvatars{free: true}, &fakePictureFetcher{err: errors.New("image host \"10.0.0.1\" is not allowed")}},
		{"too large", &fakeProviderAvatars{free: true}, &fakePictureFetcher{err: imagecache.ErrRemoteTooLarge}},
		{"not an image", &fakeProviderAvatars{free: true}, &fakePictureFetcher{err: imagecache.ErrNotImage}},
		{"gif", &fakeProviderAvatars{free: true}, &fakePictureFetcher{image: pictureImage("image/gif")}},
		{"empty type", &fakeProviderAvatars{free: true}, &fakePictureFetcher{image: pictureImage("")}},
		{"profile read failed", &fakeProviderAvatars{freeErr: errors.New("user store down")}, &fakePictureFetcher{image: pictureImage("image/png")}},
		{"store failed", &fakeProviderAvatars{free: true, storeErr: errors.New("avatar store down")}, &fakePictureFetcher{image: pictureImage("image/png")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs strings.Builder
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })
			(&ProviderPictures{avatars: tc.avatars, fetcher: tc.fetcher}).adopt(t.Context(), 7, providerPictureURL)
			if len(tc.avatars.stored) != 0 {
				t.Fatalf("stored %q", tc.avatars.stored)
			}
			if strings.Contains(logs.String(), "token=secret") {
				t.Fatalf("log line carries the picture URL token: %s", logs.String())
			}
		})
	}
}

// Sync returns while the download is still running, so a slow image host
// never holds a sign-in, and the picture lands once it finishes.
func TestProviderPictureSyncDoesNotHoldTheCaller(t *testing.T) {
	avatars := &fakeProviderAvatars{free: true, done: make(chan struct{})}
	fetcher := &fakePictureFetcher{image: pictureImage("image/png"), release: make(chan struct{})}
	(&ProviderPictures{avatars: avatars, fetcher: fetcher}).Sync(t.Context(), 7, providerPictureURL)
	select {
	case <-avatars.done:
		t.Fatal("stored before the download finished")
	default:
	}
	close(fetcher.release)
	select {
	case <-avatars.done:
	case <-time.After(5 * time.Second):
		t.Fatal("picture was not stored after the download finished")
	}
}

// The real fetcher refuses a provider URL that names a private, loopback or
// link-local address, or is not http(s), so a sign-in provider cannot aim the
// server at its own network.
func TestProviderPictureRealFetcherRefusesPrivateAddresses(t *testing.T) {
	fetcher := imagecache.NewRemoteFetcher()
	for _, raw := range []string{"http://127.0.0.1:1/a.png", "http://10.0.0.1/a.png", "http://[::1]/a.png", "http://169.254.169.254/latest/meta-data", "file:///etc/passwd"} {
		_, err := fetcher.Fetch(t.Context(), "provider-picture:7", raw)
		if err == nil || (!strings.Contains(err.Error(), "not allowed") && !strings.Contains(err.Error(), "unsupported URL scheme")) {
			t.Errorf("Fetch(%q) = %v, want a refusal before any connection", raw, err)
		}
	}
}
