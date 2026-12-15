package racing

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func ownerFixture() OwnerBook {
	return OwnerBook{Revision: 8, NextID: 5,
		Owners: []Owner{
			{ID: 1, Kind: OwnerSystem, OwnerIdentity: OwnerIdentity{Name: "FRA"}},
			{ID: 2, Kind: OwnerNPC, OwnerIdentity: OwnerIdentity{Name: "白浜牧場", Crown: "カナ", Placement: "prefix"}},
			{ID: 3, Kind: OwnerNPC, OwnerIdentity: OwnerIdentity{Name: "青空クラブ", Crown: "カナ", Placement: "prefix"}},
			{ID: 4, Kind: OwnerNPC, OwnerIdentity: OwnerIdentity{Name: "月見牧場", Crown: "ホシ", Placement: "suffix"}},
		},
		Horses: []OwnedHorse{
			{ID: 11, Name: "ｶﾅミライ", OwnerID: 1}, {ID: 90, Name: "カナツキ", OwnerID: 1},
			{ID: 16, Name: "ヤマホシ", OwnerID: 1}, {ID: 28, Name: "アカナサカ", OwnerID: 1},
			{ID: 20, Name: "ホシユキ", OwnerID: 1}, {ID: 51, Name: "カナハナ", OwnerID: 3},
			{ID: 42, Name: "カナイロ", OwnerID: 1, LockedRace: "active"},
		}}
}

func TestOwnerCrownAndBalance(t *testing.T) {
	b := ownerFixture()
	// 将来の名義を加えても自動配分で移動させない。
	b.Owners = append(b.Owners, Owner{ID: 5, Kind: "user", OwnerIdentity: OwnerIdentity{Name: "将来名義"}})
	b.NextID++
	b.Horses = append(b.Horses, OwnedHorse{ID: 98, Name: "カナアメ", OwnerID: 5})
	req := OwnerRequest{Action: "allocate", Reason: "初期設定"}
	p, err := PlanOwners(b, req)
	if err != nil || p.Eligible != 5 || p.Remaining != 1 || len(p.Excluded) != 3 || len(p.Moves) != 5 {
		t.Fatal(p, err)
	}
	for i, w := range []struct{ h, to, n int }{{11, 3, 2}, {16, 4, 1}, {90, 3, 2}, {20, 2, 0}, {28, 2, 0}} {
		m := p.Moves[i]
		if m.Horse.ID != w.h || m.To != w.to || m.Candidates != w.n || m.Match != (w.n > 0) {
			t.Fatalf("move %d: %+v", i, m)
		}
	}
	n := 2
	req.Count = &n
	req.Targets = []int{3, 2}
	partial, err := PlanOwners(b, req)
	if err != nil || partial.Remaining != 4 || len(partial.Moves) != 2 || partial.Moves[0].Horse.ID != 11 || partial.Moves[1].Horse.ID != 90 {
		t.Fatal(partial, err)
	}
	n = 0
	none, err := PlanOwners(b, req)
	if err != nil || len(none.Moves) != 0 || none.Remaining != 6 {
		t.Fatal(none, err)
	}
	// 全馬の冠名が唯一の候補に一致しても絶対条件にしない。
	b.Horses = nil
	for i := 0; i < 24; i++ {
		b.Horses = append(b.Horses, OwnedHorse{ID: 10 + i*2, OwnerID: 1, Name: "カナヒカリ"})
	}
	req.Targets = []int{2, 4}
	req.Count = nil
	large, err := PlanOwners(b, req)
	if err != nil || len(large.Counts) != 3 || large.Counts[1].After <= 12 || large.Counts[1].After > 15 || large.Counts[2].After < 9 {
		t.Fatal(large.Counts, err)
	}
	req.Targets = []int{4}
	sole, err := PlanOwners(b, req)
	if err != nil || sole.Remaining != 0 || sole.Counts[1].After != 24 {
		t.Fatal(sole, err)
	}
}

func TestOwnerGeneration(t *testing.T) {
	b := ownerFixture()
	req := OwnerRequest{Action: "generate-allocate", Reason: "追加", Generate: 4, Seed: 303, NewOnly: true, Replacements: map[int]OwnerIdentity{2: {Name: "手動牧場", Crown: "ﾎｼ", Placement: "suffix"}}}
	a, err := PlanOwners(b, req)
	if err != nil || a.Version != "npc-v1" || len(a.Changes) != 4 || a.Changes[1].Crown != "ホシ" || a.Changes[2].Crown != "" || a.Changes[0].Crown != "カナ" || a.Changes[0].ID != 5 || a.Remaining != 1 {
		t.Fatal(a, err)
	}
	for _, m := range a.Moves {
		if m.To < 5 {
			t.Fatal(m)
		}
	}
	if !reflect.DeepEqual(b, ownerFixture()) {
		t.Fatal("preview mutated master")
	}
	slices.Reverse(b.Owners)
	for range 10 {
		again, err := PlanOwners(b, req)
		if err != nil || !reflect.DeepEqual(a, again) {
			t.Fatal("unstable preview", err)
		}
	}
	b = ownerFixture()
	req = OwnerRequest{Action: "generate", Generate: 2, Reason: "追加生成", Seed: 303}
	b.Owners[1].Name = ownerNamePool(req.Seed)[0]
	p, err := PlanOwners(b, req)
	if err != nil || len(p.Moves) != 0 || len(p.Changes) != 2 || p.Changes[0].Name == b.Owners[1].Name {
		t.Fatal(p, err)
	}
	b = ownerFixture()
	for _, name := range ownerNamePool(1) {
		b.Owners = append(b.Owners, Owner{ID: b.NextID, Kind: OwnerNPC, OwnerIdentity: OwnerIdentity{Name: name}})
		b.NextID++
	}
	if _, err = PlanOwners(b, req); !errors.Is(err, ErrOwnerCandidates) {
		t.Fatal(err)
	}
}

func TestOwnerValidationAndManualChanges(t *testing.T) {
	b := ownerFixture()
	for _, name := range []string{"", " ", "＠everyone", "<@12>", "管理\n者", "牧場\u200b名", "　白浜", "12345", "ＦＲＡ", "白浜牧場", "☆", "\x00a", strings.Repeat("空", 25)} {
		if _, err := PlanOwners(b, OwnerRequest{Action: "register", Identity: OwnerIdentity{Name: name}, Reason: "登録"}); !errors.Is(err, ErrOwnerName) {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	for _, c := range []string{" ", "@role", "ｶﾅ\t", "123", "\u202eイ", strings.Repeat("カ", 10)} {
		if _, err := NormalizeOwnerIdentity(OwnerIdentity{Name: "試験牧場", Crown: c}); !errors.Is(err, ErrOwnerName) {
			t.Fatalf("crown %q: %v", c, err)
		}
	}
	p, err := PlanOwners(b, OwnerRequest{Action: "register", Reason: "初期", Identity: OwnerIdentity{Name: "秋風牧場", Crown: "ｶﾅ"}, Horses: []int{16}})
	if err != nil || p.Changes[0].Crown != "カナ" || p.Changes[0].Placement != "prefix" || p.Moves[0].To != 5 || p.Moves[0].Match {
		t.Fatal(p, err)
	}
	p, err = PlanOwners(b, OwnerRequest{Action: "edit", ID: 3, Reason: "外す", ClearCrown: true})
	if err != nil || p.Changes[0].Name != "青空クラブ" || p.Changes[0].Crown != "" || p.Before[0].Crown != "カナ" || len(p.Moves) != 0 {
		t.Fatal(p, err)
	}
	p, err = PlanOwners(b, OwnerRequest{Action: "assign", ID: 1, Reason: "戻す", Horses: []int{51}})
	if err != nil || p.Moves[0].To != 1 {
		t.Fatal(p, err)
	}
	if _, err = PlanOwners(b, OwnerRequest{Action: "assign", Reason: "移動", ID: 2, Horses: []int{42}}); !errors.Is(err, ErrOwnerLocked) {
		t.Fatal(err)
	}
	tooMany := 6
	for _, req := range []OwnerRequest{
		{Action: "assign", ID: 123, Horses: []int{16}}, {Action: "assign", ID: 2, Horses: []int{42_000}}, {Action: "assign", ID: 2, Horses: []int{16, 16}},
		{Action: "generate", Generate: 21}, {Action: "generate", Generate: 1, Replacements: map[int]OwnerIdentity{0: {Name: "対象外"}}},
		{Action: "allocate", Targets: []int{2, 2}}, {Action: "allocate", Targets: []int{1}}, {Action: "allocate", Count: &tooMany}, {Action: "allocate", NewOnly: true},
		{Action: "edit", ID: 2, Identity: OwnerIdentity{Name: "白浜牧場"}}, {Action: "delete", ID: 1},
	} {
		req.Reason = "テスト"
		if _, err := PlanOwners(b, req); err == nil {
			t.Fatalf("accepted %+v", req)
		}
	}
}
