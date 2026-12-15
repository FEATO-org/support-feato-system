package usecase

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

// StandardDatasetHeader identifies the validation-only, newline-delimited dataset.
// It deliberately excludes race seeds and full private engine inputs.
type StandardDatasetHeader struct {
	Version, SourceSHA, MasterVersion, ScheduleVersion, ConditionVersion, EngineVersion, ConfigVersion, OddsVersion string
	Seed                                                                                                            int64
	Weeks                                                                                                           int
}

type StandardDatasetRace struct {
	Start          time.Time
	Week, Division int
	Entries        []racing.OddsEntry
	Finish         []int
}

type standardDatasetLine struct {
	Header *StandardDatasetHeader `json:",omitempty"`
	Race   *StandardDatasetRace   `json:",omitempty"`
	End    *standardDatasetEnd    `json:",omitempty"`
}

type standardDatasetEnd struct {
	Races int
}

type StandardDatasetSummary struct {
	SHA256              string
	PlannedSlots, Races int
}

// GenerateStandardDataset generates each season once, using the P3/V9 engine
// and frozen production win odds. The returned digest covers the exact bytes.
func GenerateStandardDataset(ctx context.Context, out io.Writer, seed int64, weeks int, sourceSHA string) (StandardDatasetSummary, error) {
	return generateStandardDataset(ctx, out, seed, weeks, sourceSHA, racing.V9ScheduleVersion, false)
}

// GenerateSlotStandardDataset は旧検証の番組版を変えず、現在の週14枠を再生する。
func GenerateSlotStandardDataset(ctx context.Context, out io.Writer, seed int64, weeks int, sourceSHA string) (StandardDatasetSummary, error) {
	return generateStandardDataset(ctx, out, seed, weeks, sourceSHA, racing.SlotScheduleVersion, false)
}

func generateStandardDataset(ctx context.Context, out io.Writer, seed int64, weeks int, sourceSHA, schedule string, wideFour bool) (StandardDatasetSummary, error) {
	var summary StandardDatasetSummary
	if weeks < 1 || sourceSHA == "" {
		return summary, fmt.Errorf("weeks and source SHA are required")
	}
	profile, err := RacingV9Profile("V9")
	if err != nil {
		return summary, err
	}
	profile.ScheduleVersion = schedule
	hash := sha256.New()
	enc := json.NewEncoder(io.MultiWriter(out, hash))
	header := StandardDatasetHeader{Version: "1", SourceSHA: sourceSHA, Seed: seed, Weeks: weeks, MasterVersion: profile.MasterVersion, ScheduleVersion: profile.ScheduleVersion, ConditionVersion: racing.ConditionVersion, EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2, OddsVersion: racing.OddsVersion}
	if err := enc.Encode(standardDatasetLine{Header: &header}); err != nil {
		return summary, err
	}
	firstWeek := racing.WeekStart(time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC))
	season, err := simulateRacingV9(ctx, profile, seed, weeks, func(input racing.EngineInput, result racing.EngineResult) error {
		if wideFour {
			// 合成試験だけで出走馬を絞る。実番組側の共有スライスを変更しない。
			entries := make([]racing.EngineEntry, 0, 4)
			for _, entry := range input.Entries {
				if entry.Number <= 4 {
					entries = append(entries, entry)
				}
			}
			input.Entries, input.Race.Entries = entries, nil
			var rerunErr error
			result, rerunErr = racing.RunRace(input)
			if rerunErr != nil {
				return rerunErr
			}
		}
		odds, err := racing.CalculateOdds(input)
		if err != nil {
			return err
		}
		race := StandardDatasetRace{Start: input.Race.Start, Week: int(racing.WeekStart(input.Race.Start).Sub(firstWeek).Hours() / 168), Division: input.Race.Division, Entries: odds.Entries}
		for _, f := range result.Finish {
			race.Finish = append(race.Finish, f.HorseID)
		}
		if err := enc.Encode(standardDatasetLine{Race: &race}); err != nil {
			return err
		}
		summary.Races++
		return nil
	}, nil)
	if err != nil {
		return summary, err
	}
	if season.Quality.FailedWeeks != 0 || season.Quality.InvalidWeeks != 0 {
		return summary, fmt.Errorf("failed or invalid schedules")
	}
	if err := enc.Encode(standardDatasetLine{End: &standardDatasetEnd{Races: summary.Races}}); err != nil {
		return summary, err
	}
	summary.PlannedSlots = weeks * 14
	summary.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return summary, nil
}

// ReadStandardDataset streams the records so large cohorts need not fit in memory.
func ReadStandardDataset(in io.Reader, visit func(StandardDatasetRace) error) (StandardDatasetHeader, int, error) {
	var header StandardDatasetHeader
	reader := bufio.NewReader(in)
	decoder := json.NewDecoder(reader)
	var line standardDatasetLine
	if err := decoder.Decode(&line); err != nil {
		return header, 0, err
	}
	if line.Header == nil || line.Race != nil || line.End != nil || line.Header.Version != "1" || line.Header.SourceSHA == "" || line.Header.Weeks < 1 {
		return header, 0, fmt.Errorf("invalid dataset header")
	}
	header = *line.Header
	count := 0
	complete := false
	for {
		line = standardDatasetLine{}
		err := decoder.Decode(&line)
		if err == io.EOF {
			break
		}
		if err != nil {
			return header, count, err
		}
		if complete {
			return header, count, fmt.Errorf("data after dataset end")
		}
		if line.End != nil {
			if line.Header != nil || line.Race != nil || line.End.Races != count {
				return header, count, fmt.Errorf("invalid dataset end")
			}
			complete = true
			continue
		}
		if line.Header != nil || line.Race == nil || len(line.Race.Entries) < 4 || len(line.Race.Entries) > 8 || len(line.Race.Finish) != len(line.Race.Entries) || line.Race.Week < 0 || line.Race.Week >= header.Weeks || line.Race.Division < 1 || line.Race.Division > 2 {
			return header, count, fmt.Errorf("invalid race record %d", count+1)
		}
		ids := make(map[int]bool, len(line.Race.Entries))
		for _, e := range line.Race.Entries {
			if e.HorseID <= 0 || ids[e.HorseID] {
				return header, count, fmt.Errorf("invalid race entries")
			}
			ids[e.HorseID] = true
		}
		for _, id := range line.Race.Finish {
			if !ids[id] {
				return header, count, fmt.Errorf("invalid race finish")
			}
			delete(ids, id)
		}
		if err := visit(*line.Race); err != nil {
			return header, count, err
		}
		count++
	}
	if !complete {
		return header, count, fmt.Errorf("incomplete dataset")
	}
	return header, count, nil
}
