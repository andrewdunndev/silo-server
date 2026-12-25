package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/Silo-Server/silo-server/internal/imagecache"
	"github.com/Silo-Server/silo-server/internal/netguard"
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

// A picture URL can carry a token in any part, and a redirect brings another
// URL, so a failed download is logged with its cause and no part of either.
func TestProviderPictureFailureLogHidesTheURL(t *testing.T) {
	var logs strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, "connection refused"},
		{&net.DNSError{Err: "no such host", Name: "id.example.test"}, "host name lookup failed"},
		{fmt.Errorf("image host %q is not allowed: %w", "id.example.test", netguard.ErrPrivateDestination), "local network"},
		{errors.New(`failed to parse Location header "/s3cret/%zz": invalid URL escape "%zz"`), "download failed"},
	} {
		logs.Reset()
		(&ProviderPictures{avatars: &emptyAvatars{}, fetcher: pictureFetcherFunc(func(context.Context) (imagecache.RemoteImage, error) {
			return imagecache.RemoteImage{}, fmt.Errorf("http get: %w", &url.Error{Op: "Get", URL: providerPictureURL, Err: tc.cause})
		})}).adopt(t.Context(), 7, providerPictureURL)
		got := logs.String()
		if !strings.Contains(got, tc.want) || strings.Contains(got, "s3cret") || strings.Contains(got, "example.test") || strings.Contains(got, "%zz") {
			t.Errorf("log = %q, want %q and no part of a URL", got, tc.want)
		}
	}
}
