package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/FEATO-org/support-feato-system/usecase"
)

// 明示サブコマンドのみ。従来のエンジン検証やサーバからは起動しない。
func runLanes(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("racing-engine-sim lanes", flag.ContinueOnError)
	flags.SetOutput(stderr)
	seed := flags.Int64("seed", 25001, "first master seed")
	masters := flags.Int("masters", 1, "consecutive master seeds")
	weeks := flags.Int("weeks", 1, "consecutive weeks per seed (1..520)")
	candidate := flags.String("candidate", "base", "R1 candidate name, or all for one-factor sensitivity")
	dir := flags.String("schedules", "", "directory containing R00-<seed>.jsonl.gz (default: generate)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *masters < 1 || *seed > math.MaxInt64-int64(*masters-1) || *weeks < 1 || *weeks > 520 {
		return fmt.Errorf("invalid lane replay arguments")
	}
	study, err := usecase.NewLaneStudy(*candidate)
	if err != nil {
		return err
	}
	for i := range *masters {
		id := *seed + int64(i)
		if *dir == "" {
			if err := study.ObserveSeason(ctx, id, *weeks, nil); err != nil {
				return err
			}
		} else if err := readSchedule(ctx, study, *dir, id, *weeks); err != nil {
			return err
		}
	}
	return json.NewEncoder(stdout).Encode(study)
}

func readSchedule(ctx context.Context, study *usecase.LaneStudy, dir string, seed int64, weeks int) error {
	file, err := os.Open(filepath.Join(dir, fmt.Sprintf("R00-%d.jsonl.gz", seed)))
	if err != nil {
		return err
	}
	defer file.Close()
	z, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	if err := study.ObserveSeason(ctx, seed, weeks, z); err != nil {
		return err
	}
	// 短期比較で先頭52週だけ使った場合も gzip の末尾の検査を通す。
	_, err = io.Copy(io.Discard, z)
	return err
}
