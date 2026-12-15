package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/bwmarrin/discordgo"
)

type startupDB interface {
	PingContext(context.Context) error
	Close() error
}

type server struct {
	db                        startupDB
	newGateway                func(context.Context) (*gateway, error)
	startFinance              func(context.Context, *sync.WaitGroup)
	startDiscord              func(context.Context, *sync.WaitGroup, *discordgo.Session, botIdentity, interfaces.BeginDiscordRequest) commandOwner
	shutdownLimit, retryDelay time.Duration
	mode                      string
	cleanupEnabled            bool
}

// #60 の同期責任者との境界。run は全ての同期・再試行の終了を待って戻る。
// cleanup は専用 Application・単一プロセス等の条件を所有者が確認できる時だけ提供する。
type commandOwner struct {
	run     func(context.Context)
	cleanup *commandCleanup
}

type commandCleanup struct {
	developmentMode, applicationID string
	run                            func(context.Context) error
}

// DiscordGo はハンドラーを別 goroutine で起動する。受付停止と Add を同じ
// ロックで直列化し、停止後の遅着イベントが Wait をすり抜けないようにする。
type requests struct {
	ctx     context.Context
	mu      sync.Mutex
	active  bool
	pending sync.WaitGroup
}

func (r *requests) accept(active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active = active && r.ctx.Err() == nil
}

func (r *requests) begin() (context.Context, func(), bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active || r.ctx.Err() != nil {
		return nil, nil, false
	}
	r.pending.Add(1)
	request, cancel := context.WithTimeout(r.ctx, config.RacingInteractionTimeout)
	return request, func() { cancel(); r.pending.Done() }, true
}

func (s *server) serve(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var workers sync.WaitGroup
	gate := &requests{ctx: ctx}
	// 接続確認や Gateway を待たずに金融処理の復旧を開始する。
	workers.Go(func() { checkDatabase(ctx, s.db) })
	s.startFinance(ctx, &workers)
	var owner commandOwner
	var application string
	g, err := s.newGateway(ctx)
	if err == nil {
		workers.Go(func() {
			g.run(ctx, s.retryDelay, func(id botIdentity) {
				application = id.application
				owner = s.startDiscord(ctx, &workers, g.session, id, gate.begin)
				gate.accept(true)
				workers.Go(func() { owner.run(ctx) })
				log.Print("discord job=gateway status=ready")
			})
		})
		<-ctx.Done()
	} else {
		// SDK エラーの本文にはトークン・URL等が含まれ得る。
		err = errors.New("cannot create Discord session")
	}

	gate.accept(false)
	cancel()
	// 期限を超えた場合でも、実行中の取引の下で DB を閉じたり、
	// 同期中に削除を始めたりしない。通常経路の解放責任はこの一箇所だけ。
	stop, done := context.WithTimeout(context.Background(), s.shutdownLimit)
	defer done()
	stopped := make(chan error, 1)
	go func() {
		workers.Wait()
		gate.pending.Wait()
		var closeErr error
		if g != nil {
			if err == nil {
				s.cleanupCommands(stop, application, owner.cleanup)
			}
			if e := g.close(); e != nil {
				closeErr = errors.New("cannot close Discord session")
			}
		}
		if e := s.db.Close(); e != nil {
			closeErr = errors.Join(closeErr, errors.New("cannot close database"))
		}
		stopped <- closeErr
	}()
	select {
	case closeErr := <-stopped:
		return errors.Join(err, closeErr)
	case <-stop.Done():
		return errors.Join(err, errors.New("shutdown deadline exceeded"))
	}
}

func (s *server) cleanupCommands(stop context.Context, application string, cleanup *commandCleanup) {
	if !s.cleanupEnabled || s.mode == "" || cleanup == nil || cleanup.run == nil ||
		cleanup.developmentMode != s.mode || application == "" || cleanup.applicationID != application {
		return
	}
	// 親の取消を引き継がず、Close のために残り時間を確保する。
	deadline, _ := stop.Deadline()
	remaining := time.Until(deadline)
	if remaining <= 0 || stop.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(stop, min(3*time.Second, remaining/2))
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- cleanup.run(ctx) }()
	select {
	case err := <-finished:
		if err != nil {
			log.Print("discord job=command_cleanup failure=incomplete")
		}
	case <-ctx.Done():
		log.Print("discord job=command_cleanup failure=timeout")
	}
}

func checkDatabase(ctx context.Context, db startupDB) {
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(probe); err != nil {
		if ctx.Err() == nil {
			log.Printf("database job=startup_ping %s", racingFailureFields(err))
		}
		return
	}
	log.Print("database job=startup_ping status=ok")
}
