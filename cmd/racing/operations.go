package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func runOperations(ctx context.Context, args []string, getenv func(string) string, out, diagnostic io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: racing operations status|preview|activate|reconcile|retry-delivery|retry-dm|standard-sales|standard-profile-approve|standard-profile-digest|weekly-bonus [flags]")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	var week, job, message, guild, actor, request, raceID, userID *string
	var bonusWeek, reviewedSHA *string
	var slot *int
	var apply, admissions, confirmedAbsent *bool
	var market, target, profile, profileDigest *string
	var predictionReady *bool
	switch args[0] {
	case "status", "preview":
	case "weekly-bonus":
		bonusWeek = flags.String("week", "", "future JST Monday (immutable YYYY-MM-DD)")
		reviewedSHA = flags.String("reviewed-sha", "", "reviewed V2 simulation result digest")
		guild = flags.String("guild", "", "installed guild ID")
		actor = flags.String("actor", "", "authorized administrator Discord ID")
		request = flags.String("request", "", "unique maintenance interaction ID")
		apply = flags.Bool("apply", false, "authorize one-time V2 start after economic review")
	case "activate":
		week = flags.String("week", "", "initial JST Monday YYYY-MM-DD (immutable after activation)")
		slot = flags.Int("slot", 0, "confirmed initial slot from preview")
		guild = flags.String("guild", "", "installed guild ID")
		actor = flags.String("actor", "", "administrator Discord ID")
		request = flags.String("request", "", "unique maintenance interaction ID")
		apply = flags.Bool("apply", false, "authorize management boundary creation")
	case "reconcile":
		apply = flags.Bool("apply", false, "authorize financial and race state changes")
		admissions = flags.Bool("admissions", false, "allow new race sales and daily loans during reconciliation")
	case "retry-delivery":
		apply = flags.Bool("apply", false, "authorize retry of one failed delivery job")
		job = flags.String("job", "", "exact failed delivery key")
		message = flags.String("message", "", "manually verified Discord message ID for an uncertain send")
		confirmedAbsent = flags.Bool("confirmed-absent", false, "authorize resend after confirming the message is absent")
	case "standard-sales":
		apply = flags.Bool("apply", false, "authorize changes to future race offerings")
		market = flags.String("market", "", "contract (certified single-win), win (multi-win), place, quinella, or exacta")
		target = flags.String("state", "", "on or off")
		profile = flags.String("profile", "", "previously approved versioned price profile")
		profileDigest = flags.String("digest", "", "exact approved price profile digest")
		predictionReady = flags.Bool("prediction-ready", false, "deprecated compatibility flag; prediction information is no longer a sale prerequisite")
		guild = flags.String("guild", "", "installed guild ID")
		actor = flags.String("actor", "", "administrator Discord ID")
		request = flags.String("request", "", "unique maintenance interaction ID")
	case "standard-profile-digest":
		profile = flags.String("profile", "", "versioned standard price profile")
	case "standard-profile-approve":
		apply = flags.Bool("apply", false, "record approval of the exact price profile")
		profile = flags.String("profile", "", "versioned price profile")
		profileDigest = flags.String("digest", "", "exact price profile digest")
		guild = flags.String("guild", "", "installed guild ID")
		actor = flags.String("actor", "", "administrator Discord ID")
		request = flags.String("request", "", "unique approval interaction ID")
	case "retry-dm":
		apply = flags.Bool("apply", false, "authorize retry of one failed private delivery")
		raceID = flags.String("race", "", "race ID")
		userID = flags.String("user", "", "recipient Discord ID")
		message = flags.String("message", "", "verified DM message ID")
		confirmedAbsent = flags.Bool("confirmed-absent", false, "authorize resend after confirming the DM is absent")
		guild = flags.String("guild", "", "installed guild ID")
		actor = flags.String("actor", "", "administrator Discord ID")
		request = flags.String("request", "", "unique maintenance interaction ID")
	case "-h", "--help":
		fmt.Fprintln(out, "usage: racing operations status|preview|activate|reconcile|retry-delivery|retry-dm|standard-sales|standard-profile-approve|standard-profile-digest|weekly-bonus [flags]")
		return nil
	default:
		return errors.New("unknown racing operations command")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || apply != nil && !*apply || week != nil && (*week == "" || *slot < 1 || *slot > 14 || *guild == "" || *actor == "" || *request == "") || job != nil && (*job == "" || *message != "" && *confirmedAbsent) || raceID != nil && (*raceID == "" || *userID == "" || *guild == "" || *actor == "" || *request == "" || *message != "" && *confirmedAbsent) {
		return errors.New("supply required flags and explicit -apply for state changes")
	}
	if bonusWeek != nil && (*bonusWeek == "" || *reviewedSHA != usecase.WeeklyBonusReviewSHA || *actor == "" || *guild == "" || *request == "") {
		return errors.New("weekly-bonus requires a future Monday, reviewed-sha, guild, actor and request")
	}
	if market != nil && (*market == "" || *target != "on" && *target != "off" || *guild == "" || *actor == "" || *request == "") {
		return errors.New("standard-sales requires market, state, guild, actor and request")
	}
	if args[0] == "standard-profile-approve" && (*profile == "" || *profileDigest == "" || *guild == "" || *actor == "" || *request == "") {
		return errors.New("standard-profile-approve requires profile, digest, guild, actor and request")
	}
	if args[0] == "standard-profile-digest" {
		id := racing.StandardProfile(*profile)
		digest := racing.StandardProfileDigest(id)
		if digest == "" {
			return errors.New("unknown standard price profile")
		}
		return writeJSON(out, infrastructure.StandardProfileApproval{Profile: id, Digest: digest})
	}
	db, err := openRacingDB(getenv)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	store := infrastructure.NewRacingFinanceRepository(db)
	ops := usecase.NewRacingOperations(store, usecase.NewRacingFinance(store))
	delivery := infrastructure.NewRacingDeliveryRepository(db)
	switch args[0] {
	case "weekly-bonus":
		if err := usecase.NewRacingFinance(store).PlanWeeklyBonus(ctx, *bonusWeek, *reviewedSHA, usecase.RacingAdminActor{GuildID: *guild, UserID: *actor, InteractionID: *request}); err != nil {
			return err
		}
		return writeJSON(out, map[string]string{"start_week": *bonusWeek, "reviewed_sha": *reviewedSHA})
	case "preview":
		preview, err := store.PreviewRacingActivation(ctx)
		if err != nil {
			return err
		}
		return writeJSON(out, preview)
	case "standard-sales":
		change := infrastructure.StandardSaleChange{Market: racing.StandardKind(*market), Enabled: *target == "on",
			Profile: racing.StandardProfile(*profile), ProfileDigest: *profileDigest, PredictionReady: *predictionReady}
		if err := store.ChangeStandardSale(ctx, change, usecase.RacingAdminActor{GuildID: *guild, UserID: *actor, InteractionID: *request}); err != nil {
			return err
		}
		return writeJSON(out, change)
	case "standard-profile-approve":
		approval := infrastructure.StandardProfileApproval{Profile: racing.StandardProfile(*profile), Digest: *profileDigest}
		if err := store.ApproveStandardProfile(ctx, approval, usecase.RacingAdminActor{GuildID: *guild, UserID: *actor, InteractionID: *request}); err != nil {
			return err
		}
		return writeJSON(out, approval)
	case "retry-delivery":
		return delivery.Retry(ctx, *job, *message, *confirmedAbsent)
	case "retry-dm":
		return delivery.RetryDMAs(ctx, *raceID, *userID, *message, *confirmedAbsent, usecase.RacingAdminActor{GuildID: *guild, UserID: *actor, InteractionID: *request})
	case "activate":
		preview, err := store.PreviewRacingActivation(ctx)
		if err != nil {
			return err
		}
		if preview.Week != *week || preview.Slot != *slot {
			return errors.New("activation preview changed; preview and confirm again")
		}
		if err := store.ConfirmRacingActivation(ctx, preview, usecase.RacingAdminActor{GuildID: *guild, UserID: *actor, InteractionID: *request}); err != nil {
			return err
		}
	case "reconcile":
		status, err := ops.Reconcile(ctx, *admissions)
		if writeErr := writeJSON(out, status); writeErr != nil {
			return writeErr
		}
		return err
	}
	status, err := ops.Status(ctx)
	if err != nil {
		return err
	}
	deliveryStatus, err := delivery.Diagnostics(ctx)
	if err != nil {
		return errors.New("racing delivery schema or database unavailable")
	}
	runtime := config.DefaultRacingOperationsConfig()
	report := struct {
		usecase.RacingOperationsStatus
		CurrentWeek                       string
		CurrentItemDelay, ClockDifference string
		Versions                          map[string]string
		Runtime                           config.RacingOperationsConfig
		Delivery                          infrastructure.RacingDeliveryDiagnostic
	}{RacingOperationsStatus: status, Delivery: deliveryStatus, Runtime: runtime,
		Versions: map[string]string{"master_default": racing.DefaultMasterVersion, "schedule_default": racing.SlotScheduleVersion,
			"condition": racing.ConditionVersion, "engine": racing.EngineVersion, "engine_config": racing.EngineConfigVersion2,
			"odds": racing.OddsVersion}, CurrentWeek: racing.WeekStart(status.DatabaseTime).Format("2006-01-02"),
		ClockDifference: time.Since(status.DatabaseTime).Round(time.Millisecond).String(),
	}
	if !status.NextScheduled.IsZero() {
		report.CurrentItemDelay = max(0, status.DatabaseTime.Sub(status.NextScheduled)).Round(time.Millisecond).String()
	}
	return writeJSON(out, report)
}
