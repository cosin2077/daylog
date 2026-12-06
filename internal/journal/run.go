package journal

import (
	"context"
	"daylog/internal/platform"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"daylog/internal/native"
)

type Runner struct {
	Background      func(context.Context)
	Store           *Store
	Config          Config
	Source          native.Source
	Key             func() string
	mu              sync.Mutex
	status          Status
	pauseUntil      time.Time
	paused          bool
	canAnalyze      bool
	analysisCancel  context.CancelFunc
	draft           Batch
	lastFingerprint Fingerprint
	lastApp         string
	lastFrame       string
	observedState   string
	observedApp     string
	observedAt      time.Time
	observationGap  int
	lastTick        time.Time
	lastCleanup     time.Time
	lastInventory   time.Time
	wake            chan struct{}
}

type Control struct {
	Op      string `json:"op"`
	Minutes int    `json:"minutes,omitempty"`
}

func (r *Runner) snapshot() Status      { r.mu.Lock(); defer r.mu.Unlock(); return r.status }
func (r *Runner) CurrentConfig() Config { r.mu.Lock(); defer r.mu.Unlock(); return r.Config }

func (r *Runner) Run(ctx context.Context) (runErr error) {
	if err := r.Config.Validate(); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(r.Store.Root, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = platform.TryLock(lock); err != nil {
		return errors.New("Daylog is already running")
	}
	defer platform.Unlock(lock)
	if err = r.Store.cleanupJobs(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.wake = make(chan struct{}, 1)
	r.status = Status{PID: os.Getpid(), StartedAt: time.Now().UTC(), IdleAfterSeconds: r.Config.IdleSeconds}
	if err = r.restorePause(time.Now()); err != nil {
		return err
	}
	if err = ReadJSON(filepath.Join(r.Store.Root, "draft.json"), &r.draft); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("draft recovery failed")
	}
	if len(r.draft.Frames) > 0 {
		if err = r.seal(); err != nil {
			return err
		}
	}
	listener, cleanup, err := platform.ListenControl(r.Store.Root)
	if err != nil {
		return err
	}
	defer cleanup()
	var workers sync.WaitGroup
	workers.Add(1)
	go func() { defer workers.Done(); r.serve(ctx, listener, cancel) }()
	workers.Add(1)
	go func() { defer workers.Done(); r.analysisLoop(ctx) }()
	if r.Background != nil {
		workers.Add(1)
		go func() { defer workers.Done(); r.Background(ctx) }()
	}
	defer func() {
		cancel()
		listener.Close()
		workers.Wait()
		r.noteState(time.Now(), "stopped", "")
		if sealErr := r.seal(); sealErr != nil {
			r.setSealError(sealErr)
			runErr = errors.Join(runErr, fmt.Errorf("记录已停止，但草稿尚未封批，数据已保留：%w", sealErr))
		}
		r.publish()
	}()
	for {
		delay := r.step(ctx, time.Now())
		r.publish()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-r.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (r *Runner) serve(ctx context.Context, listener net.Listener, cancel context.CancelFunc) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		// Bounded, serial local control requests: no arbitrary tool dispatch.
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		var command Control
		err = json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&command)
		if err == nil {
			r.mu.Lock()
			switch command.Op {
			case "status":
			case "pause":
				if command.Minutes < 1 || command.Minutes > 1440 {
					err = errors.New("暂停时长须为 1–1440 分钟")
					break
				}
				r.paused = true
				r.canAnalyze = false
				if r.analysisCancel != nil {
					r.analysisCancel()
				}
				r.pauseUntil = time.Now().Add(time.Duration(command.Minutes) * time.Minute)
				r.status.Paused = true
				until := r.pauseUntil.UTC()
				r.status.PauseUntil = &until
				if saveErr := r.Store.SavePause(true, &until); saveErr != nil {
					err = errors.New("本次暂停已生效，但无法保存重启后的暂停状态；请检查数据目录权限")
				}
			case "resume":
				if saveErr := r.Store.SavePause(false, nil); saveErr != nil {
					err = errors.New("无法保存恢复状态，记录仍暂停；请检查数据目录权限")
					break
				}
				r.paused = false
				r.pauseUntil = time.Time{}
				r.status.Paused = false
				r.status.PauseUntil = nil
			case "forget":
				if command.Minutes < 1 || command.Minutes > 1440 {
					err = errors.New("清理时长须为 1–1440 分钟")
					break
				}
				if r.analysisCancel != nil {
					r.analysisCancel()
				}
				cutoff := time.Now().UTC().Add(-time.Duration(command.Minutes) * time.Minute)
				var keptFrames []Frame
				for _, f := range r.draft.Frames {
					if f.At.Before(cutoff) {
						keptFrames = append(keptFrames, f)
					}
				}
				var keptObs []Observation
				for _, o := range r.draft.Observations {
					if o.At.Before(cutoff) {
						keptObs = append(keptObs, o)
					}
				}
				if len(keptFrames) == 0 {
					r.draft = Batch{}
					r.lastFrame = ""
				} else {
					r.draft.Frames = keptFrames
					r.draft.Observations = keptObs
					r.lastFrame = keptFrames[len(keptFrames)-1].ID
				}
				r.observedState = ""
				r.observedApp = ""
				// Release r.mu before scanning disk so status/step never stalls behind I/O.
				r.mu.Unlock()
				forgetRes, forgetErr := r.Store.Forget(cutoff)
				r.mu.Lock()
				if forgetErr != nil {
					err = forgetErr
				} else {
					r.status.LastForget = &forgetRes
				}
			case "reload":
				reloaded, loadErr := ReadConfig(r.Store.Root)
				if loadErr != nil {
					err = loadErr
					break
				}
				r.Config = reloaded
				r.status.IdleAfterSeconds = reloaded.IdleSeconds
			case "stop":
				r.canAnalyze = false
				cancel()
			default:
				err = errors.New("不支持的控制操作")
			}
			r.mu.Unlock()
		}
		if err != nil {
			message := err.Error()
			if command.Op == "" {
				message = "控制请求无效"
			}
			_ = json.NewEncoder(conn).Encode(map[string]string{"control_error": message})
		} else {
			_ = json.NewEncoder(conn).Encode(r.snapshot())
		}
		conn.Close()
		if command.Op != "" && command.Op != "status" {
			select {
			case r.wake <- struct{}{}:
			default:
			}
		}
		if ctx.Err() != nil {
			return
		}
	}
}

func SendControl(root string, c Control) (Status, error) {
	var status Status
	conn, err := platform.DialControl(root)
	if err != nil {
		return status, errors.New("Daylog is not running")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err = json.NewEncoder(conn).Encode(c); err != nil {
		return status, err
	}
	err = json.NewDecoder(conn).Decode(&status)
	if err == nil && status.ControlError != "" {
		err = errors.New(status.ControlError)
	}
	return status, err
}

func (r *Runner) setError(reason string) { r.mu.Lock(); r.status.Error = reason; r.mu.Unlock() }

func (r *Runner) step(ctx context.Context, now time.Time) time.Duration {
	cfg := r.CurrentConfig()
	env, err := r.Source.Environment(ctx)
	if err != nil {
		r.mu.Lock()
		r.canAnalyze = false
		activeCancel := r.analysisCancel
		r.mu.Unlock()
		if activeCancel != nil {
			activeCancel()
		}
		r.noteState(now, "environment_unavailable", "")
		r.setError("environment_unavailable")
		return time.Minute
	}
	p := PowerPolicy(cfg, env)
	r.observationGap = min(cfg.MaxGapSeconds, 2*max(cfg.MinSaveSeconds, int(p.Delay/time.Second)))
	r.mu.Lock()
	if r.paused && !r.pauseUntil.IsZero() && !now.Before(r.pauseUntil) {
		r.paused = false
		r.pauseUntil = time.Time{}
	}
	paused := r.paused
	r.status.Paused = paused
	r.status.PauseUntil = nil
	if paused && !r.pauseUntil.IsZero() {
		at := r.pauseUntil
		r.status.PauseUntil = &at
	}
	r.canAnalyze = p.CanAnalyze && !paused
	activeCancel := r.analysisCancel
	r.mu.Unlock()
	if (!p.CanAnalyze || paused) && activeCancel != nil {
		activeCancel()
	}
	if paused || p.PauseReason != "" {
		state := p.PauseReason
		if paused {
			state = "paused"
		}
		r.noteState(now, state, "")
		if err = r.seal(); err != nil {
			r.setSealError(err)
		} else {
			r.setError(p.PauseReason)
		}
		return p.Delay
	}
	if cfg.IdleSeconds > 0 && env.IdleSeconds >= float64(cfg.IdleSeconds) {
		idleAt := now.Add(-time.Duration((env.IdleSeconds - float64(cfg.IdleSeconds)) * float64(time.Second)))
		// Polling may be sparse on battery. End work at the known threshold,
		// but never backdate across the last confirmed active poll or startup.
		if r.lastTick.IsZero() || idleAt.Before(r.lastTick) {
			idleAt = now
		}
		if idleAt.Before(r.observedAt) {
			idleAt = r.observedAt
		}
		r.noteState(idleAt, "idle", "")
		r.mu.Lock()
		r.status.SkippedIdle++
		r.mu.Unlock()
		if err = r.seal(); err != nil {
			r.setSealError(err)
		} else {
			r.setError("")
		}
		return p.Delay
	}
	if MatchesBlockedApp(env.App, cfg.BlockedApps) || MatchesBlockedTitle(env.WindowTitle, cfg.BlockedTitleKeywords) {
		r.noteState(now, "blocked", "")
		r.mu.Lock()
		r.status.SkippedBlocked++
		r.mu.Unlock()
		if err = r.seal(); err != nil {
			r.setSealError(err)
		} else {
			r.setError("")
		}
		return p.Delay
	}
	if !env.Permission {
		r.noteState(now, "screen_permission_required", "")
		r.setError("screen_permission_required")
		return time.Minute
	}
	if !r.lastTick.IsZero() && now.Sub(r.lastTick) > 3*p.Delay {
		r.noteState(now, "missing", "")
		if err = r.seal(); err != nil {
			r.setSealError(err)
			return p.Delay
		}
	}
	r.lastTick = now
	r.noteState(now, "active", env.App)
	r.mu.Lock()
	shouldSeal := len(r.draft.Frames) > 0 && now.Sub(r.draft.Start) >= time.Duration(cfg.BatchSeconds)*time.Second
	if shouldSeal {
		r.draft.End = r.draft.Start.Add(time.Duration(cfg.BatchSeconds) * time.Second)
	}
	r.mu.Unlock()
	if shouldSeal {
		if err = r.seal(); err != nil {
			r.setSealError(err)
			return p.Delay
		}
	}
	pending, err := r.Store.Pending(0)
	if err != nil {
		r.setError("storage_read_failed")
		return p.Delay
	}
	if len(pending) >= cfg.MaxPendingBatches {
		r.noteState(now, "queue_full", "")
		r.setError("queue_full")
		return p.Delay
	}
	if now.Sub(r.lastCleanup) > 10*time.Minute {
		if err = r.Store.Cleanup(cfg, now); err != nil {
			r.setError("cleanup_failed")
			return p.Delay
		}
		r.lastCleanup = now
	}
	// Polling the power/idle state does not imply taking a screenshot. Avoid
	// capture + JPEG + decode entirely during the minimum retention interval.
	r.mu.Lock()
	previousSave := r.status.LastSaved
	previousCapture := r.status.LastCapture
	r.mu.Unlock()
	captureInterval := time.Duration(cfg.MinSaveSeconds) * time.Second
	if p.Delay > captureInterval {
		captureInterval = p.Delay
	}
	if (previousSave != nil && now.Sub(*previousSave) < captureInterval) || (previousCapture != nil && now.Sub(*previousCapture) < captureInterval) {
		return p.Delay
	}
	data, err := r.Source.Capture(ctx, native.CaptureOptions{Height: cfg.Height, Quality: cfg.Quality, WindowID: cfg.WindowID, Blocked: cfg.BlockedApps})
	if err != nil {
		if errors.Is(err, native.ErrBlocked) {
			r.noteState(now, "blocked", "")
			r.mu.Lock()
			r.status.SkippedBlocked++
			r.status.Error = ""
			r.mu.Unlock()
			return p.Delay
		}
		r.noteState(now, "capture_unavailable", "")
		r.setError("capture_unavailable_check_permission")
		return p.Delay
	}
	after, environmentErr := r.Source.Environment(ctx)
	if environmentErr != nil || after.Locked || after.ScreenOff || !after.Permission || (cfg.WindowID == 0 && after.App != env.App) {
		r.noteState(now, "capture_unavailable", "")
		r.setError("capture_unavailable_check_permission")
		return p.Delay
	}
	if MatchesBlockedApp(after.App, cfg.BlockedApps) || MatchesBlockedTitle(after.WindowTitle, cfg.BlockedTitleKeywords) {
		r.noteState(now, "blocked", "")
		r.mu.Lock()
		r.status.SkippedBlocked++
		r.status.Error = ""
		r.mu.Unlock()
		return p.Delay
	}
	r.mu.Lock()
	interrupted := r.paused
	r.mu.Unlock()
	if interrupted || ctx.Err() != nil {
		return p.Delay
	}
	r.mu.Lock()
	r.status.Captures++
	at := now.UTC()
	r.status.LastCapture = &at
	r.mu.Unlock()
	fp, err := FingerprintJPEG(data)
	if err != nil {
		r.setError("invalid_capture")
		return p.Delay
	}
	app := env.App
	if cfg.WindowID != 0 {
		app = fmt.Sprintf("window:%d", cfg.WindowID)
	}
	r.mu.Lock()
	lastFrame := r.lastFrame
	r.mu.Unlock()
	if lastFrame != "" && app == r.lastApp && !VisualChanged(cfg, fp, r.lastFingerprint) {
		r.mu.Lock()
		r.status.SkippedUnchanged++
		r.mu.Unlock()
		if err = r.observe(Observation{At: now.UTC(), App: app, FrameID: lastFrame, State: "sampled"}); err != nil {
			r.setError("observation_write_failed")
		} else {
			r.setError("")
		}
		return p.Delay
	}
	// Serialize the final evidence write with pause acknowledgement. A pause
	// arriving during JPEG processing must not leave a new raw frame behind.
	r.mu.Lock()
	if r.paused || ctx.Err() != nil {
		r.mu.Unlock()
		return p.Delay
	}
	frame, err := r.Store.SaveFrame(now, app, data, cfg)
	if err != nil {
		r.mu.Unlock()
		r.setError("raw_storage_full_or_write_failed")
		return p.Delay
	}
	if len(r.draft.Frames) == 0 {
		gap := r.observationGap
		r.draft = Batch{AppSource: native.AppSource, SchemaVersion: 2, ID: ID(now), Start: now.UTC(), MaxGapSeconds: gap, SupportGapSeconds: cfg.MaxGapSeconds}
	}
	frame.Change = Difference(fp, r.lastFingerprint)
	frame.Reason = "change"
	if r.lastFrame == "" {
		frame.Reason = "first"
	} else if app != r.lastApp {
		frame.Reason = "app_change"
	}
	r.draft.Frames = append(r.draft.Frames, frame)
	r.draft.End = now.UTC().Add(time.Second)
	r.lastFrame = frame.ID
	r.mu.Unlock()
	if err = r.observe(Observation{At: now.UTC(), App: app, FrameID: frame.ID, State: "sampled"}); err != nil {
		r.setError("draft_write_failed")
		return p.Delay
	}
	r.lastFingerprint = fp
	r.lastApp = app
	r.mu.Lock()
	r.status.Saved++
	r.status.StorageBytes += int64(len(data))
	at = now.UTC()
	r.status.LastSaved = &at
	r.status.Error = ""
	r.mu.Unlock()
	return p.Delay
}

func (r *Runner) setSealError(err error) {
	if errors.Is(err, ErrQueueFull) {
		r.setError("queue_full")
	} else {
		r.setError("batch_seal_failed")
	}
}
func (r *Runner) seal() error {
	r.mu.Lock()
	if len(r.draft.Frames) == 0 {
		r.mu.Unlock()
		return nil
	}
	draftCopy := r.draft
	draftCopy.Frames = append([]Frame(nil), r.draft.Frames...)
	draftCopy.Observations = append([]Observation(nil), r.draft.Observations...)
	cfg := r.Config
	r.mu.Unlock()

	if err := r.Store.SealDraft(draftCopy, cfg); err != nil {
		return err
	}
	r.mu.Lock()
	if r.draft.ID == draftCopy.ID {
		r.draft = Batch{}
		r.lastFrame = ""
	}
	r.mu.Unlock()
	return nil
}

func (r *Runner) publish() {
	pending, err := r.Store.Pending(0)
	if err == nil {
		r.mu.Lock()
		r.status.Pending = len(pending)
		r.status.FailedBatches = 0
		r.status.InterruptedBatches = 0
		r.status.AttentionBatches = 0
		r.status.NextRetry = nil
		for _, b := range pending {
			if PreparationState(b) == "interrupted" {
				r.status.InterruptedBatches++
			}
			if PreparationState(b) == "failed" {
				r.status.FailedBatches++
				if b.FailureRounds > 6 {
					r.status.AttentionBatches++
				}
			}
			next := RetryTime(b)
			if b.LastError != "" && next.After(time.Now()) && (r.status.NextRetry == nil || next.Before(*r.status.NextRetry)) {
				at := next
				r.status.NextRetry = &at
			}
		}
		r.mu.Unlock()
	}
	if time.Since(r.lastInventory) >= 10*time.Minute {
		size, err := r.Store.RawBytes()
		if err == nil {
			r.mu.Lock()
			r.status.StorageBytes = size
			r.mu.Unlock()
			r.lastInventory = time.Now()
		}
	}
	r.mu.Lock()
	r.status.UpdatedAt = time.Now().UTC()
	r.mu.Unlock()
}

func (r *Runner) analysisLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		cfg := r.CurrentConfig()
		if !cfg.AI.Enabled && !cfg.Agent.Enabled {
			r.mu.Lock()
			r.status.AnalysisState = "disabled"
			r.mu.Unlock()
			continue
		}
		env, err := r.Source.Environment(ctx)
		if err != nil || !PowerPolicy(cfg, env).CanAnalyze {
			r.mu.Lock()
			r.status.AnalysisState = "power_paused"
			r.mu.Unlock()
			continue
		}
		r.mu.Lock()
		allowed := r.canAnalyze
		r.mu.Unlock()
		if !allowed {
			continue
		}
		pending, err := r.Store.Pending(0)
		if err != nil {
			continue
		}
		b, ready := nextAnalysis(pending, time.Now())
		if !ready {
			r.mu.Lock()
			r.status.AnalysisState = "waiting"
			r.mu.Unlock()
			continue
		}
		workCtx, cancel := context.WithCancel(ctx)
		r.mu.Lock()
		if r.paused || !r.canAnalyze || ctx.Err() != nil {
			r.mu.Unlock()
			cancel()
			continue
		}
		r.analysisCancel = cancel
		r.status.AnalysisState = "running"
		r.status.AnalysisBatch = b.ID
		r.status.AnalysisError = ""
		r.mu.Unlock()
		key := ""
		if cfg.AI.Enabled && r.Key != nil {
			key = r.Key()
		}
		analysisErr := r.Store.AnalyzeConfigured(workCtx, b.ID, cfg, key, "", nil)
		cancel()
		r.mu.Lock()
		r.analysisCancel = nil
		r.status.AnalysisBatch = ""
		if analysisErr == nil {
			at := time.Now().UTC()
			r.status.LastAnalysis = &at
			r.status.AnalysisState = "idle"
		} else {
			r.status.AnalysisState = "retry_wait"
			r.status.AnalysisError = redact(analysisErr.Error(), nil)
			if errors.Is(analysisErr, context.Canceled) {
				r.status.AnalysisState = "interrupted"
			}
			if errors.Is(analysisErr, ErrDailyBudget) {
				r.status.AnalysisState = "budget_exhausted"
			}
		}
		r.mu.Unlock()

	}
}
