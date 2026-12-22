package bootstrap

import (
	"context"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
)

// IsNewServer reports whether no server has run on this database: it holds no
// account, and no start has recorded its calendar-feed key epoch, which every
// start since that sentinel exists records before it listens. A restored backup
// carries accounts, and a server whose accounts were all deleted keeps the
// epoch, so both count as existing.
func IsNewServer(ctx context.Context, repositories *db.Repositories) (bool, error) {
	_, recorded, err := repositories.AppState.Get(ctx, models.AppStateKeyCalendarFeedKeyEpoch)
	if err != nil || recorded {
		return false, err
	}
	accounts, err := repositories.Users.CountUsers(ctx)
	return err == nil && accounts == 0, err
}
