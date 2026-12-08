package groups

import (
	"testing"

	"fiatjaf.com/nostr/nip29"
	"github.com/livekit/protocol/auth"
	"github.com/stretchr/testify/require"

	"github.com/fiatjaf/pyramid/global"
)

func TestLiveKitServerTokenNamesTheRoom(t *testing.T) {
	prevKey := global.Settings.Groups.LiveKitAPIKey
	prevSecret := global.Settings.Groups.LiveKitAPISecret
	defer func() {
		global.Settings.Groups.LiveKitAPIKey = prevKey
		global.Settings.Groups.LiveKitAPISecret = prevSecret
	}()

	global.Settings.Groups.LiveKitAPIKey = "key"
	global.Settings.Groups.LiveKitAPISecret = "secret-secret-secret-secret-secret"

	group := &Group{Group: nip29.Group{Address: nip29.GroupAddress{ID: "quiche"}}}

	verifier, err := auth.ParseAPIToken(group.generateLiveKitServerToken())
	require.NoError(t, err)
	_, grants, err := verifier.Verify(global.Settings.Groups.LiveKitAPISecret)
	require.NoError(t, err)
	require.True(t, grants.Video.RoomAdmin)
	require.Equal(t, "quiche", grants.Video.Room)
}
