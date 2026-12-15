package usecase

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
)

// Tips は作者が承認したカタログのみ。個別の競走データから文章を生成しない。
//
//go:embed racing_tips.json
var racingTipJSON []byte

// 廃止は再有効化可能な enabled=false と区別し、永久欠番をここに残す。
var retiredRacingTips = map[int]bool{}

var ErrRacingTips = errors.New("racing tips unavailable")

const (
	TipsOff         = "off"
	TipsSequential  = "sequential"
	TipsRandom      = "random"
	RacingTipWindow = 150 * time.Minute
	tipFooter       = "FEATO Racing Association ｜ 予想のヒント"
)

func RacingTipSlot(at time.Time) time.Time {
	t := at.In(financeJST)
	return time.Date(t.Year(), t.Month(), t.Day(), 9, 0, 0, 0, financeJST)
}

func RacingTipKey(slot time.Time) string { return "tips:" + slot.In(financeJST).Format(time.DateOnly) }

type RacingTipSettings struct {
	Mode, Previous string
	Since, Changed time.Time
	Cycle          int64
}

func ValidTipMode(mode string) bool {
	return mode == TipsSequential || mode == TipsRandom || mode == TipsOff
}

// 09:00 のあとでモードだけを切り替えても、当日の遅延配送は元の巡回方法。
// 停止だけは即時。再開時に当日分を遡って選び直さない。
func (s RacingTipSettings) At(slot time.Time) string {
	if s.Mode == TipsOff || s.Since.IsZero() || !s.Since.Before(slot) {
		return TipsOff
	}
	if !s.Changed.Before(slot) {
		return s.Previous
	}
	return s.Mode
}

func (s RacingTipSettings) Set(mode string, now time.Time) RacingTipSettings {
	if mode == s.Mode {
		return s
	}
	s.Previous = s.At(RacingTipSlot(now))
	if s.Mode == TipsOff {
		s.Since = now
	}
	s.Mode, s.Changed = mode, now
	return s
}

type RacingTip struct {
	Number                int
	Category, Title, Body string
	Version               int
	Enabled               bool
	Requires              []string
}

// 運用中の保存版だけを受け取る。未導入・未確認の版を既定値で補わない。
type RacingTipRules struct {
	Master, Schedule, Engine, Config, Odds, WinModel string
	Conditions                                       []string
	Entries                                          int
}

func (r RacingTipRules) permits(key string) (known, applied bool) {
	switch key {
	case "master:1-2":
		return true, r.Master == "1" || r.Master == "2"
	case "schedule:1-4":
		return true, r.Schedule == "1" || r.Schedule == "2" || r.Schedule == "3" || r.Schedule == "4"
	case "engine:1/config:1-2":
		return true, r.Engine == "1" && (r.Config == "1" || r.Config == "2")
	case "condition:1":
		if r.Entries < 4 || r.Entries > 8 || len(r.Conditions) != r.Entries {
			return true, false
		}
		for _, v := range r.Conditions {
			if v != "1" {
				return true, false
			}
		}
		return true, true
	case "fixed-win:1":
		// 形式3も固定した競走評価から単勝を算定する。未知の価格モデルは対象外。
		return true, r.Odds == "1" || (r.Odds == "2" && r.WinModel == "1") || (r.Odds == "3" && r.WinModel == "safe-win-1")
	}
	return false, false
}

func (r RacingTipRules) Allows(required []string) bool {
	for _, key := range required {
		if _, ok := r.permits(key); !ok {
			return false
		}
	}
	return len(required) > 0
}

type RacingTipMessage struct {
	Header, Title, Body, Footer string
	Requires                    []string
}

func (t RacingTip) Message() RacingTipMessage {
	return RacingTipMessage{
		Header: fmt.Sprintf("🏇 SFS Racing Tips No.%03d", t.Number),
		Title:  t.Title, Body: t.Body, Footer: tipFooter, Requires: t.Requires,
	}
}

func tipText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && len(utf16.Encode([]rune(s))) <= limit &&
		!strings.ContainsAny(s, "@<>") && !strings.Contains(s, "://") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (m RacingTipMessage) Valid(number int) bool {
	return number > 0 && m.Header == fmt.Sprintf("🏇 SFS Racing Tips No.%03d", number) &&
		m.Footer == tipFooter && tipText(m.Title, 256) && tipText(m.Body, 4096)
}

func validateRacingTips(tips []RacingTip, retired map[int]bool) error {
	next := 1
	for _, t := range tips {
		for retired[next] {
			next++
		}
		if t.Number != next || t.Version < 1 || !tipText(t.Category, 64) || !t.Message().Valid(t.Number) || len(t.Requires) == 0 {
			return ErrRacingTips
		}
		for _, key := range t.Requires {
			if known, _ := (RacingTipRules{}).permits(key); !known {
				return ErrRacingTips
			}
		}
		next++
	}
	for retired[next] {
		next++
	}
	if next != len(tips)+len(retired)+1 {
		return ErrRacingTips
	}
	return nil
}

func RacingTipCatalog(rules RacingTipRules) (registered int, active []RacingTip, err error) {
	var tips []RacingTip
	if json.Unmarshal(racingTipJSON, &tips) != nil || validateRacingTips(tips, retiredRacingTips) != nil {
		return 0, nil, ErrRacingTips
	}
	for _, tip := range tips {
		if tip.Enabled && rules.Allows(tip.Requires) {
			active = append(active, tip)
		}
	}
	return len(tips), active, nil
}

type RacingTipHistory struct {
	Posted, Held map[int]bool
	Last         int
	LastAt       time.Time
}

type RacingTipStatus struct {
	Mode, Today                            string
	Next, LastAt                           time.Time
	Cycle                                  int64
	Registered, Active, Posted, Held, Last int
}

// 送信結果が判明していない番号を表示済みにも未投稿候補にも数えない。
// その番号の照合だけが残った場合も旧巡回のまま待つ。
func (h RacingTipHistory) Pick(mode string, active []RacingTip) (tip RacingTip, newCycle bool) {
	if mode != TipsSequential && mode != TipsRandom {
		return
	}
	var choices []RacingTip
	unposted := false
	for _, candidate := range active {
		if !h.Posted[candidate.Number] {
			unposted = true
			if !h.Held[candidate.Number] {
				choices = append(choices, candidate)
			}
		}
	}
	if !unposted {
		for _, candidate := range active {
			if !h.Held[candidate.Number] {
				choices = append(choices, candidate)
			}
		}
	}
	if len(choices) == 0 {
		return
	}
	// 新巡回の初回が未送信で失効した場合にも、前回との連続を避ける。
	if len(h.Posted) == 0 || !unposted {
		if len(choices) > 1 {
			for i, candidate := range choices {
				if candidate.Number == h.Last {
					choices = append(choices[:i], choices[i+1:]...)
					break
				}
			}
		}
	}
	index := 0
	if mode == TipsRandom {
		index = rand.IntN(len(choices))
	}
	return choices[index], !unposted
}

type RacingTipDelivery struct {
	Slot      time.Time
	Remaining time.Duration
	Message   RacingTipMessage
}
