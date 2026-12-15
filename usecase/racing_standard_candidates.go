package usecase

import (
	"fmt"
	"io"
	"math"
	"sort"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// CandidateBin keeps raw denominators so masters can be compared without
// treating correlated selections from the same race as independent samples.
type CandidateBin struct {
	Events, Hits, Stake, Payout int64
	Probability, Brier, LogLoss float64
	ExpectedPayout              float64
	RefundPrice, PlusOne, Cap   int64
	Corrected, ReductionTenths  int64
}

type CandidateReport struct {
	Header                 StandardDatasetHeader
	Model, Caps            string
	Races, Certified       int64
	Unavailable            map[string]int64
	UnavailableReasons     map[string]int64
	TotalVariationSum      float64
	MaxTotalVariation      float64
	WinChanged, WinReduced int64
	MaxWinReduction        int
	Bins                   map[string]*CandidateBin
}

// AnalyzeCertifiedCandidates evaluates saved prices and the model's prediction
// against shared actual outcomes. The price table was already certified by
// FreezeCertifiedOdds; no certificate depends on actual finishing order.
func AnalyzeCertifiedCandidates(in io.Reader, model, caps string) (CandidateReport, error) {
	return analyzeCertifiedCandidates(in, model, caps, false)
}

// AnalyzeCertifiedPlace は既存の検証データと価格証明を共用し、複勝の実際の
// 発売倍率ごとに集計する。過去の candidate 出力とそのハッシュは変えない。
func AnalyzeCertifiedPlace(in io.Reader, model, caps string) (CandidateReport, error) {
	return analyzeCertifiedCandidates(in, model, caps, true)
}

func analyzeCertifiedCandidates(in io.Reader, model, caps string, placeDetail bool) (CandidateReport, error) {
	report := CandidateReport{Model: model, Caps: caps, Bins: make(map[string]*CandidateBin), Unavailable: make(map[string]int64), UnavailableReasons: make(map[string]int64)}
	profile, err := racing.NewStandardProfile(model, caps)
	if err != nil {
		return report, err
	}
	spec, err := racing.StandardProfileSpecification(profile)
	if err != nil {
		return report, err
	}
	header, count, err := ReadStandardDataset(in, func(race StandardDatasetRace) error {
		distribution, err := racing.NewDepthRankDistribution(race.Entries, spec.Temperatures)
		if err != nil {
			return err
		}
		snapshot := racing.OddsSnapshot{RaceID: "validation", Version: racing.OddsVersion, Entries: race.Entries}
		if err := racing.FreezeCertifiedOdds(&snapshot, racing.StandardSales{MultiWin: true, Place: true, Quinella: true, Exacta: true}, profile); err != nil {
			return fmt.Errorf("race %d price/certificate: %w", report.Races+1, err)
		}
		report.Races++
		ids, oldWin := make([]int, 0, len(race.Entries)), make(map[int]int, len(race.Entries))
		for _, e := range race.Entries {
			ids = append(ids, e.HorseID)
			oldWin[e.HorseID] = e.Tenths
		}
		if err := snapshot.ValidateStandardOdds(ids); err != nil {
			return fmt.Errorf("race %d certificate validation: %w", report.Races, err)
		}
		report.Certified++
		for _, market := range snapshot.Standard.Unavailable {
			report.UnavailableReasons[string(market.Kind)+"/"+market.Reason]++
		}
		certificate := snapshot.Standard.Certificate
		pByResult := make(map[[3]int]float64, len(distribution.Third))
		for _, outcome := range distribution.Third {
			pByResult[outcome.Horses] = outcome.Probability
		}
		var variation float64
		for _, outcome := range certificate.Outcomes {
			q := float64(outcome.Weight) / float64(certificate.Denominator)
			variation += math.Abs(q - pByResult[outcome.Horses])
		}
		variation /= 2
		report.TotalVariationSum += variation
		report.MaxTotalVariation = max(variation, report.MaxTotalVariation)
		rules := make(map[racing.StandardKind]racing.StandardRule)
		for _, rule := range snapshot.Standard.Rules {
			rules[rule.Kind] = rule
		}
		for _, kind := range []racing.StandardKind{racing.TicketWin, racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta} {
			rule, exists := rules[kind]
			if !exists {
				report.Unavailable[string(kind)]++
				continue
			}
			var prices []racing.StandardPrice
			for _, price := range snapshot.Standard.Prices {
				if price.Kind == kind {
					prices = append(prices, price)
				}
			}
			sort.Slice(prices, func(i, j int) bool {
				if prices[i].Tenths == prices[j].Tenths {
					return prices[i].Key < prices[j].Key
				}
				return prices[i].Tenths < prices[j].Tenths
			})
			coefficient := spec.PriceCoefficient(kind)
			var placeMass float64
			var placed int
			for rank, price := range prices {
				p, err := distribution.Probability(kind, price.Selection, rule.Places)
				if err != nil {
					return err
				}
				if kind == racing.TicketWin {
					for _, entry := range race.Entries {
						if entry.HorseID == price.Selection[0] {
							p = entry.Probability
							break
						}
					}
				}
				won := rule.Hit(price.Selection, race.Finish)
				band := "mid"
				switch {
				case rank == 0:
					band = "top"
				case rank == len(prices)-1:
					band = "bottom"
				}
				keys := []string{fmt.Sprintf("%s/all", kind), fmt.Sprintf("%s/field/%d", kind, len(ids)),
					fmt.Sprintf("%s/division/%d", kind, race.Division), fmt.Sprintf("%s/probability/%d", kind, min(int(p*10), 9)), fmt.Sprintf("%s/rank/%s", kind, band)}
				if kind == racing.TicketPlace {
					placeMass += p
					if won {
						placed++
					}
					if placeDetail {
						group := "regular"
						switch price.Tenths {
						case 10:
							group = "even"
						case 11:
							group = "plus-one"
						case rule.MaxTenths:
							group = "cap"
						}
						keys = append(keys, "place/price/"+group)
					}
				}
				nominal := oldWin[price.Selection[0]]
				if kind != racing.TicketWin {
					nominal, err = racing.PriceTenths(p, coefficient, 11, rule.MaxTenths)
					if err != nil {
						return err
					}
				}
				if kind == racing.TicketWin {
					reduction := nominal - price.Tenths
					if reduction != 0 {
						report.WinChanged++
						report.WinReduced += int64(reduction)
						report.MaxWinReduction = max(report.MaxWinReduction, reduction)
					}
				}
				for _, key := range keys {
					bin := report.Bins[key]
					if bin == nil {
						bin = &CandidateBin{}
						report.Bins[key] = bin
					}
					bin.Events++
					bin.Stake += 10
					bin.Probability += p
					bin.ExpectedPayout += p * float64(price.Tenths)
					bin.Brier += p * p
					bin.LogLoss -= math.Log(math.Max(1-p, math.SmallestNonzeroFloat64))
					if won {
						bin.Hits++
						bin.Payout += int64(price.Tenths)
						bin.Brier += 1 - 2*p
						bin.LogLoss += math.Log(math.Max(1-p, math.SmallestNonzeroFloat64)) - math.Log(math.Max(p, math.SmallestNonzeroFloat64))
					}
					if price.Tenths == 10 {
						bin.RefundPrice++
					}
					if price.Tenths == 11 {
						bin.PlusOne++
					}
					if price.Tenths == rule.MaxTenths {
						bin.Cap++
					}
					if price.Tenths < nominal {
						bin.Corrected++
						bin.ReductionTenths += int64(nominal - price.Tenths)
					}
				}
			}
			// 全競走を合算して相殺せず、発売した競走ごとに予測と実着順を照合する。
			if kind == racing.TicketPlace && (len(prices) != len(ids) || placed != rule.Places ||
				math.Abs(placeMass-float64(rule.Places)) > 1e-12) {
				return fmt.Errorf("race %d: inconsistent place market: mass %.15g, hits %d, places %d", report.Races, placeMass, placed, rule.Places)
			}
		}
		return nil
	})
	report.Header = header
	if int64(count) != report.Races {
		return report, fmt.Errorf("race count mismatch")
	}
	return report, err
}
