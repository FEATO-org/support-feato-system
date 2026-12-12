package usecase

// RacingLegacyResult identifies an existing result message and the exact
// database snapshot on which read-only verification was based.
type RacingLegacyResult struct {
	Guild, Channel, RaceID, MessageID string
	JobKey, NoticeKey                 string
	Snapshot                          [32]byte
}
