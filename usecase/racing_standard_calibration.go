package usecase

import (
	"fmt"
	"io"
	"math"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// StandardCalibrationBin stores sums and denominators, allowing pooled results
// to be computed correctly across masters and discrete event types.
type StandardCalibrationBin struct {
	Events, Hits, LowerClamps, UpperClamps                  int64
	ProbabilitySum, BrierSum, LogLossSum, ExpectedPayoutSum float64
	Stake, Payout                                           int64
}

type StandardCalibrationReport struct {
	Header      StandardDatasetHeader
	Races       int
	Temperature float64
	Bins        map[string]*StandardCalibrationBin
}

// AnalyzeStandardDataset applies one rank distribution to every selection in
// a race. Caps and the place 1.0 sensitivity are validation-only candidates.
func AnalyzeStandardDataset(in io.Reader, temperature float64) (StandardCalibrationReport, error) {
	report := StandardCalibrationReport{Temperature: temperature, Bins: make(map[string]*StandardCalibrationBin)}
	header, count, err := ReadStandardDataset(in, func(race StandardDatasetRace) error {
		distribution, err := racing.NewRankDistribution(race.Entries, temperature)
		if err != nil {
			return err
		}
		ids := make([]int, len(race.Entries))
		for i, e := range race.Entries {
			ids[i] = e.HorseID
		}
		places := 2
		if len(ids) == 8 {
			places = 3
		}
		for _, kind := range []racing.StandardKind{racing.TicketPlace, racing.TicketQuinella, racing.TicketExacta} {
			selections, err := racing.StandardSelections(kind, ids)
			if err != nil {
				return err
			}
			for _, selection := range selections {
				p, err := distribution.Probability(kind, selection, places)
				if err != nil {
					return err
				}
				won := false
				switch kind {
				case racing.TicketPlace:
					for _, id := range race.Finish[:places] {
						if id == selection[0] {
							won = true
						}
					}
				case racing.TicketQuinella:
					won = (selection[0] == race.Finish[0] && selection[1] == race.Finish[1]) || (selection[1] == race.Finish[0] && selection[0] == race.Finish[1])
				case racing.TicketExacta:
					won = selection[0] == race.Finish[0] && selection[1] == race.Finish[1]
				}
				caps := []int{1000}
				if kind == racing.TicketQuinella {
					caps = []int{1000, 2500, 5000}
				}
				if kind == racing.TicketExacta {
					caps = []int{1000, 2500, 5000, 10000}
				}
				for _, cap := range caps {
					minima := []int{11}
					if kind == racing.TicketPlace {
						minima = []int{11, 10}
					}
					for _, minimum := range minima {
						price, err := racing.PriceTenths(p, .90, minimum, cap)
						if err != nil {
							return err
						}
						prefix := fmt.Sprintf("%s/min_%d/max_%d", kind, minimum, cap)
						keys := []string{prefix + "/all", fmt.Sprintf("%s/field_%d", prefix, len(ids)), fmt.Sprintf("%s/div_%d", prefix, race.Division), fmt.Sprintf("%s/probability_%d", prefix, min(int(p*10), 9))}
						for _, key := range keys {
							bin := report.Bins[key]
							if bin == nil {
								bin = &StandardCalibrationBin{}
								report.Bins[key] = bin
							}
							bin.Events++
							bin.Stake += 10
							bin.ProbabilitySum += p
							bin.ExpectedPayoutSum += p * float64(price)
							if 9/p < float64(minimum) {
								bin.LowerClamps++
							}
							if 9/p > float64(cap) {
								bin.UpperClamps++
							}
							y := 0.0
							if won {
								y = 1
								bin.Hits++
								bin.Payout += int64(price)
							}
							bin.BrierSum += (p - y) * (p - y)
							bin.LogLossSum -= y*math.Log(math.Max(p, math.SmallestNonzeroFloat64)) + (1-y)*math.Log(math.Max(1-p, math.SmallestNonzeroFloat64))
						}
					}
				}
			}
		}
		return nil
	})
	report.Header, report.Races = header, count
	return report, err
}
