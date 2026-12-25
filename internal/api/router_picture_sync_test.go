package api

import (
	"context"
	"testing"

	"github.com/Silo-Server/silo-server/internal/config"
)

type pictureSyncRecorder struct {
	sync func(ctx context.Context, userID int, pictureURL string)
}

func (r *pictureSyncRecorder) SetPictureSync(sync func(ctx context.Context, userID int, pictureURL string)) {
	r.sync = sync
}

// Without this wiring every sign-in still works, but no provider picture is
// ever adopted and nothing says so.
func TestRouterConnectsPictureSyncToAccountResolver(t *testing.T) {
	cfg, err := config.LoadFromDB(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	resolver := &pictureSyncRecorder{}
	NewRouter(Dependencies{
		Config:            cfg,
		AppContext:        t.Context(),
		UserStoreProvider: discordWiringStores{},
		AccountResolver:   resolver,
	})
	if resolver.sync == nil {
		t.Fatal("the router set no picture sync on the account resolver")
	}
}
