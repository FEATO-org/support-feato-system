package usecase

type RacingDMJob struct {
	RaceID, User, Token, Channel, MessageID string
	Attempts                                int
	Uncertain                               bool
}
