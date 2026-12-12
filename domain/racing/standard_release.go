package racing

type StandardProfileState string

const (
	StandardCandidate StandardProfileState = "candidate"
	StandardApproved  StandardProfileState = "approved"
	StandardRetired   StandardProfileState = "retired"
)

// StandardRelease records a product decision separately from database consent
// to start selling it in a guild. A digest is pinned explicitly at adoption.
type StandardRelease struct {
	Profile                 StandardProfile
	Digest                  string
	State                   StandardProfileState
	Default                 bool
	Place, Quinella, Exacta bool
	PredictionEvidence      string
}

func (r StandardRelease) CanLaunch() bool {
	return r.State == StandardApproved && r.Digest != "" && r.Digest == StandardProfileDigest(r.Profile)
}

func (r StandardRelease) CanSell(kind StandardKind) bool {
	if !r.CanLaunch() {
		return false
	}
	switch kind {
	case TicketWin:
		return true
	case TicketPlace:
		return r.Place
	case TicketQuinella:
		return r.Quinella && r.PredictionEvidence != ""
	case TicketExacta:
		return r.Exacta && r.PredictionEvidence != ""
	default:
		return false
	}
}

// No candidates have been formally adopted. A later release must pin the
// approved digest and explicit markets here, along with reviewed #94–#97
// evidence before pair markets may be enabled.
var standardReleases = []StandardRelease{}

func StandardReleaseManifest() []StandardRelease {
	return append([]StandardRelease(nil), standardReleases...)
}

func (s StandardSales) PermittedBy(release StandardRelease) bool {
	return release.CanLaunch() && s.Profile == release.Profile && s.ProfileDigest == release.Digest &&
		(!s.Place || release.CanSell(TicketPlace)) &&
		(!s.Quinella || release.CanSell(TicketQuinella)) &&
		(!s.Exacta || release.CanSell(TicketExacta))
}
