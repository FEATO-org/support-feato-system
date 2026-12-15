package masterpreview

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

var (
	ErrAuthority       = errors.New("master preview authority unavailable")
	ErrStale           = errors.New("master preview expired or stale")
	ErrConfirmation    = errors.New("master confirmation does not match preview")
	ErrRequestConflict = errors.New("master request or preview already used")
)

type Scope struct {
	Guild, Channel, Actor string
}

// Access の値は入力ファイルでなく、認証済みinteractionと現在の導入設定から受け取る想定。
type Access struct {
	Scope
	ConfiguredGuild            string
	AllowListed, Administrator bool
}

func (a Access) permitted() bool {
	return a.AllowListed && a.Administrator && a.Guild != "" && a.Guild == a.ConfiguredGuild &&
		a.Channel != "" && a.Actor != ""
}

// Boundary は同じトランザクションから得る確認用の値。History は旧番組・実開催の
// 入力照合用digest。前週が同じでも履歴内容が変化したプレビューは確定しない。
type Boundary struct {
	Current, Pending Ref
	LatestWeek       time.Time
	History          [32]byte
}

func (b Boundary) normalized() Boundary {
	b.LatestWeek = b.LatestWeek.UTC()
	return b
}

type Review struct {
	candidate Candidate
	boundary  Boundary
	scope     Scope
	created   time.Time
	expires   time.Time
	effective time.Time
	reason    string
	digest    [32]byte
}

func (r Review) Digest() [32]byte       { return r.digest }
func (r Review) EffectiveAt() time.Time { return r.effective }
func (r Review) ExpiresAt() time.Time   { return r.expires }

// Preview は書き込みも認証トークン発行もしない。digestは内容固定用であり、認証に使わない。
func Preview(c Candidate, state Boundary, access Access, reason string, now time.Time) (Review, error) {
	if !access.permitted() {
		return Review{}, ErrAuthority
	}
	if !c.snapshot.ref.valid() || c.inputDigest == [32]byte{} || now.IsZero() ||
		reason == "" || strings.TrimSpace(reason) != reason || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 256 {
		return Review{}, ErrConfirmation
	}
	if c.base != state.Current || state.Pending != (Ref{}) {
		return Review{}, ErrStale
	}
	r := Review{
		candidate: c, boundary: state.normalized(), scope: access.Scope, reason: reason,
		created: now.UTC(), expires: now.UTC().Add(2 * time.Minute), // 既存の管理確認に合わせた検証値
	}
	if c.mode == Edit {
		if state.LatestWeek.IsZero() || !state.LatestWeek.Equal(racing.WeekStart(state.LatestWeek)) || state.History == [32]byte{} {
			return Review{}, ErrStale
		}
		r.effective = nextWeek(state.LatestWeek)
		// 既に始まった週に遡及しない。週が変わる時刻で確認も打ち切る。
		if !now.Before(r.effective) {
			return Review{}, ErrStale
		}
		if r.effective.Before(r.expires) {
			r.expires = r.effective.UTC()
		}
	} else if !state.LatestWeek.IsZero() || state.History != [32]byte{} {
		return Review{}, ErrStale
	}
	raw, err := json.Marshal(struct {
		Version                  string
		Mode                     Mode
		Boundary                 Boundary
		Snapshot                 Ref
		Source                   [32]byte
		Scope                    Scope
		Created, Expires, Effect time.Time
		Reason                   string
	}{InputVersion, c.mode, r.boundary, c.snapshot.ref, c.inputDigest, r.scope, r.created, r.expires, r.effective, r.reason})
	if err != nil {
		return Review{}, err
	}
	r.digest = sha256.Sum256(raw)
	return r, nil
}

type Confirmation struct {
	ReviewDigest [32]byte
	RequestID    string
}

type Receipt struct {
	Scope
	Confirmation
	Mode        Mode
	Candidate   Ref
	EffectiveAt time.Time
	At          time.Time
	Reason      string
}

type Decision struct {
	Receipt  Receipt
	Snapshot Snapshot // 再送では空。適用処理は呼ばない。
	Replay   bool
}

// Confirm は確定取引の判定だけを行う。既存receiptは操作IDまたは確認digestでロック下に
// 検索し、なければ候補と監査・receiptを不可分に保存する想定。呼び出し側で現在の権限を再確認する。
func Confirm(r Review, answer Confirmation, state Boundary, access Access, now time.Time, existing *Receipt) (Decision, error) {
	if !access.permitted() || access.Scope != r.scope {
		return Decision{}, ErrAuthority
	}
	if answer.RequestID == "" || r.digest == [32]byte{} || r.digest != answer.ReviewDigest {
		return Decision{}, ErrConfirmation
	}
	if now.Before(r.created) || !now.Before(r.expires) {
		return Decision{}, ErrStale
	}
	if existing != nil {
		if existing.Confirmation != answer || existing.Scope != access.Scope || existing.Mode != r.candidate.mode ||
			existing.Candidate != r.candidate.snapshot.ref || !existing.EffectiveAt.Equal(r.effective) || existing.Reason != r.reason {
			return Decision{}, ErrRequestConflict
		}
		return Decision{Receipt: *existing, Replay: true}, nil
	}
	if state.normalized() != r.boundary {
		return Decision{}, ErrStale
	}
	return Decision{Receipt: Receipt{
		Scope: r.scope, Confirmation: answer, Mode: r.candidate.mode, Candidate: r.candidate.snapshot.ref,
		EffectiveAt: r.effective, At: now.UTC(), Reason: r.reason,
	}, Snapshot: r.candidate.snapshot}, nil
}
