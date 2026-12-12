package usecase

import (
	"errors"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

var ErrNoApprovedStandardProfile = errors.New("no formally approved standard racing default profile")

// StandardAdminPlan is a comparable snapshot bound to an admin confirmation.
type StandardAdminPlan struct {
	Action                          string
	Guild                           string
	SettingsRevision, SalesRevision int64
	Before, After                   racing.StandardSales
	Release                         racing.StandardRelease
	ApprovedForGuild                bool
}
