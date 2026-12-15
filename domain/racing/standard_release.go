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
	Trifecta                bool   `json:",omitempty"`
	Wide                    bool   `json:",omitempty"`
	Trio                    bool   `json:",omitempty"`
	PredictionEvidence      string // Optional historical metadata; not a sale gate.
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
		return r.Quinella
	case TicketExacta:
		return r.Exacta
	case TicketWide, TicketTrifecta, TicketTrio:
		spec, err := StandardProfileSpecification(r.Profile)
		return err == nil && (kind == TicketWide && r.Wide && spec.WideCeiling != 0 ||
			kind == TicketTrifecta && r.Trifecta && spec.TrifectaCeiling != 0 ||
			kind == TicketTrio && r.Trio && spec.TrioCeiling != 0)
	default:
		return false
	}
}

// R4X1/B is adopted for trial operation (PR #118, standard-r4.md).
// All four markets are approved for trial operation. Prediction information
// (#94–#97) is a separate UX improvement, not a sale prerequisite.
// The pinned digest must not be regenerated automatically at startup.
var standardReleases = []StandardRelease{
	{
		Profile:  "r4x1-b-v1",
		Digest:   "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13",
		State:    StandardApproved,
		Default:  true,
		Place:    true,
		Quinella: true,
		Exacta:   true,
	},
}

func StandardReleaseManifest() []StandardRelease {
	return append([]StandardRelease(nil), standardReleases...)
}

func (s StandardSales) PermittedBy(release StandardRelease) bool {
	return release.CanLaunch() && s.Profile == release.Profile && s.ProfileDigest == release.Digest &&
		(!s.Place || release.CanSell(TicketPlace)) &&
		(!s.Quinella || release.CanSell(TicketQuinella)) &&
		(!s.Exacta || release.CanSell(TicketExacta)) &&
		(!s.Trifecta || release.CanSell(TicketTrifecta)) &&
		(!s.Wide || release.CanSell(TicketWide)) &&
		(!s.Trio || release.CanSell(TicketTrio))
}
