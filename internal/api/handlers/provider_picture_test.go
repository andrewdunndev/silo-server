package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Silo-Server/silo-server/internal/imagecache"
)

type pictureFetcherFunc func(ctx context.Context) (imagecache.RemoteImage, error)

func (f pictureFetcherFunc) Fetch(ctx context.Context, _, _ string) (imagecache.RemoteImage, error) {
	return f(ctx)
}

// emptyAvatars is a primary profile with no avatar that keeps what it is given.
type emptyAvatars struct{ stored []byte }

func (*emptyAvatars) PrimaryProfileLacksAvatar(context.Context, int) (bool, error) { return true, nil }

func (a *emptyAvatars) StoreProviderAvatar(_ context.Context, _ int, data []byte) (bool, error) {
	a.stored = data
	return true, nil
}

const providerPictureURL = "https://id.example.test/s3cret/a.png?code=s3cret"

// Sync returns while the picture is still downloading, and the end of the
// sign-in request does not stop the download.
func TestProviderPictureSyncOutlivesTheSignInRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		avatars := &emptyAvatars{}
		release := make(chan struct{})
		request, endRequest := context.WithCancel(t.Context())
		(&ProviderPictures{avatars: avatars, fetcher: pictureFetcherFunc(func(ctx context.Context) (imagecache.RemoteImage, error) {
			select {
			case <-release:
				return imagecache.RemoteImage{Data: []byte("picture"), ContentType: "image/png"}, nil
			case <-ctx.Done():
				return imagecache.RemoteImage{}, ctx.Err()
			}
		})}).Sync(request, 7, providerPictureURL)
		endRequest()
		synctest.Wait()
		close(release)
		synctest.Wait()
		if !bytes.Equal(avatars.stored, []byte("picture")) {
			t.Fatalf("stored = %q, want the downloaded picture", avatars.stored)
		}
	})
}

// A picture URL can carry a token in any part, so a failed download is logged
// with its cause and without the URL.
func TestProviderPictureFailureLogHidesTheURL(t *testing.T) {
	var logs strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	(&ProviderPictures{avatars: &emptyAvatars{}, fetcher: pictureFetcherFunc(func(context.Context) (imagecache.RemoteImage, error) {
		return imagecache.RemoteImage{}, fmt.Errorf("http get: %w", &url.Error{Op: "Get", URL: providerPictureURL, Err: errors.New("connection refused")})
	})}).adopt(t.Context(), 7, providerPictureURL)
	if got := logs.String(); !strings.Contains(got, "connection refused") || strings.Contains(got, "s3cret") {
		t.Fatalf("log = %q, want the cause without the URL", got)
	}
}
