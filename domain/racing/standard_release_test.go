package racing

import "testing"

func TestStandardTrialReleaseManifest(t *testing.T) {
	const profile StandardProfile = "r4x1-b-v1"
	const digest = "23cde9d5f1440299507269873999fae31b8f4d2038f12520f58cb9c2fd00df13"
	var launch StandardRelease
	defaults := 0
	for _, release := range StandardReleaseManifest() {
		if release.Default {
			defaults++
			launch = release
		}
	}
	if defaults != 1 || launch.Profile != profile || launch.Digest != digest || !launch.CanLaunch() {
		t.Fatalf("invalid default release: %d %+v", defaults, launch)
	}
	if !launch.CanSell(TicketWin) || !launch.CanSell(TicketPlace) ||
		launch.CanSell(TicketQuinella) || launch.CanSell(TicketExacta) {
		t.Fatalf("unexpected trial markets: %+v", launch)
	}
	sales := StandardSales{Profile: profile, ProfileDigest: digest, MultiWin: true, Place: true}
	if !sales.PermittedBy(launch) {
		t.Fatal("trial launch must be permitted")
	}
	for _, pair := range []StandardKind{TicketQuinella, TicketExacta} {
		invalid := sales
		invalid.Quinella = pair == TicketQuinella
		invalid.Exacta = pair == TicketExacta
		if invalid.PermittedBy(launch) {
			t.Fatalf("unprepared market permitted: %s", pair)
		}
	}
	out := standardOddsFixture(8)
	if err := FreezeCertifiedOdds(&out, sales, profile); err != nil {
		t.Fatal(err)
	}
	if out.PurchaseLimit() != 1000 {
		t.Fatalf("unexpected purchase limit: %d", out.PurchaseLimit())
	}
	if len(out.Standard.Rules) != 2 || len(out.Standard.Prices) != 16 {
		t.Fatalf("unexpected staged price table: %+v", out.Standard.Rules)
	}
}
