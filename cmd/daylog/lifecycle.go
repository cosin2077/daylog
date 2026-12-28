package main

import (
	"context"
	"daylog/internal/platform"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"daylog/internal/journal"
	"daylog/internal/native"
	"daylog/internal/service"
	"daylog/internal/update"
)

type updateResult struct {
	Check      update.Check
	WasRunning bool
	WasPaused  bool
	WasService bool
	Restarted  bool
}

func performAppUpdate(ctx context.Context, s *journal.Store, source string, force bool) (updateResult, error) {
	exe, err := os.Executable()
	if err != nil {
		return updateResult{}, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return updateResult{}, err
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if platform.IsWindows {
		app = exe
	}
	var res updateResult
	var previousRuntime journal.Status
	res.Check, err = update.Install(ctx, source, app, version, force, func() error {
		res.WasService = service.IsLoaded(s.Root)
		previous, probe := journal.SendControl(s.Root, journal.Control{Op: "status"})
		if probe != nil {
			stopped, stopErr := recorderStopped(s.Root)
			if stopErr != nil {
				return stopErr
			}
			if !stopped || res.WasService {
				return errors.New("记录进程仍在运行但控制接口未就绪，请稍后重试更新")
			}
			return nil
		}
		if err := s.SavePause(previous.Paused, previous.PauseUntil); err != nil {
			return err
		}
		res.WasRunning = true
		res.WasPaused = previous.Paused
		previousRuntime = previous
		return stopRuntime(ctx, s.Root)
	}, func() error {
		if res.WasRunning && res.WasService {
			home, _ := os.UserHomeDir()
			if err := service.Start(home, s.Root); err != nil {
				return errors.New("应用已更新，但后台重启失败；原暂停状态已保留")
			}
			if _, err := waitRestartReady(ctx, func() (journal.Status, error) { return journal.SendControl(s.Root, journal.Control{Op: "status"}) }, previousRuntime); err != nil {
				return errors.New("应用已更新，但后台未就绪；原暂停状态已保留，请运行 daylog doctor 检查")
			}
			res.Restarted = true
		}
		return nil
	})
	return res, err
}

func installedExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

func migrateDefaultData(ctx context.Context, root, command string) error {
	if platform.IsWindows {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	old := filepath.Join(home, "Library", "Application Support", "Daylog")
	if _, err = os.Lstat(old); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	// Check conflicts before changing a running service.
	if _, err = os.Lstat(root); err == nil {
		_, err = journal.MigrateRoot(old, root)
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	previous, probe := journal.SendControl(old, journal.Control{Op: "status"})
	// A read-only query during migration must never resume a paused recorder.
	wasRunning := probe == nil && !previous.Paused
	login := service.StartsAtLogin(home, old)
	if err = stopRuntime(ctx, old); err != nil {
		return err
	}
	if _, err = journal.MigrateRoot(old, root); err != nil {
		return err
	}
	if err = removeServiceFile(home, old); err != nil {
		return err
	}
	if command != "stop" && (login || wasRunning && command != "start") {
		exe, err := installedExecutable()
		if err != nil {
			return err
		}
		if _, err = service.Install(home, root, exe, login); err != nil {
			return err
		}
		if wasRunning && command != "start" {
			return service.Start(home, root)
		}
	}
	return nil
}

func removeServiceFile(home, root string) error {
	return service.Uninstall(home, root)
}

func stopRuntime(ctx context.Context, root string) error {
	_, _ = journal.SendControl(root, journal.Control{Op: "stop"})
	if err := service.Stop(root); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(root, "daemon.lock"), os.O_RDWR, 0600)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		if err = platform.TryLock(f); err == nil {
			_ = platform.Unlock(f)
			return nil
		}
		if !errors.Is(err, platform.ErrBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("记录进程仍在收尾，请稍后再试")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

type startActions struct {
	permission func(context.Context, string) error
	install    func() error
	launch     func() error
	status     func() (journal.Status, error)
	resume     func() error
	stop       func() error
	clearPause func() error
}

// The same entry point handles a first run, an already running daemon and a
// paused daemon. Permission denial must not register or launch a recorder.
func startWith(ctx context.Context, root string, a startActions) (journal.Status, error) {
	status, probeErr := a.status()
	needsLaunch := probeErr != nil || status.Error == "screen_permission_required"
	if !needsLaunch {
		if status.Paused {
			if err := a.resume(); err != nil {
				return status, err
			}
		} else {
			return status, nil
		}
	} else {
		if err := a.permission(ctx, root); err != nil {
			return journal.Status{}, err
		}
		if probeErr == nil {
			if err := a.stop(); err != nil {
				return journal.Status{}, err
			}
		}
		if err := a.install(); err != nil {
			return journal.Status{}, err
		}
		if a.clearPause != nil {
			if err := a.clearPause(); err != nil {
				return journal.Status{}, err
			}
		}
		if err := a.launch(); err != nil {
			return journal.Status{}, err
		}
	}
	return waitRuntimeReady(ctx, a.status, false)
}

// A launchctl success is only a request acknowledgement. Require the new
// daemon to publish its first status before reporting a successful restart.
func waitRuntimeReady(ctx context.Context, probe func() (journal.Status, error), allowPaused bool) (journal.Status, error) {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		status, err := probe()
		if err == nil && (allowPaused || !status.Paused) && !status.UpdatedAt.IsZero() {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return journal.Status{}, ctx.Err()
		case <-deadline.C:
			return journal.Status{}, errors.New("后台尚未就绪，请运行 daylog start 重试")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

type restartActions struct {
	managed    bool
	status     func() (journal.Status, error)
	savePause  func(bool, *time.Time) error
	clearPause func() error
	permission func(context.Context, string) error
	install    func() error
	stop       func() error
	launch     func() error
}

func restartWith(ctx context.Context, root string, a restartActions) (journal.Status, error) {
	previous, err := a.status()
	if err != nil {
		if a.stop != nil {
			if err = a.stop(); err != nil {
				return journal.Status{}, err
			}
		}
		if a.permission != nil {
			if err = a.permission(ctx, root); err != nil {
				return journal.Status{}, err
			}
		}
		if a.install != nil {
			if err = a.install(); err != nil {
				return journal.Status{}, err
			}
		}
		if a.clearPause != nil {
			if err = a.clearPause(); err != nil {
				return journal.Status{}, err
			}
		}
		if err = a.launch(); err != nil {
			return journal.Status{}, fmt.Errorf("后台启动失败：%w", err)
		}
		return waitRuntimeReady(ctx, a.status, false)
	}
	if !a.managed {
		return journal.Status{}, errors.New("当前不是已配置的后台服务；请结束前台 run，再用 daylog start 启动")
	}
	if err = a.savePause(previous.Paused, previous.PauseUntil); err != nil {
		return journal.Status{}, err
	}
	if err = a.stop(); err != nil {
		return journal.Status{}, err
	}
	if err = a.launch(); err != nil {
		return journal.Status{}, fmt.Errorf("后台启动失败，原暂停与登录自启配置已保留：%w", err)
	}
	return waitRestartReady(ctx, a.status, previous)
}

func waitRestartReady(ctx context.Context, probe func() (journal.Status, error), previous journal.Status) (journal.Status, error) {
	status, err := waitRuntimeReady(ctx, func() (journal.Status, error) {
		current, err := probe()
		if err == nil && (current.PID <= 0 || current.StartedAt.IsZero() || current.StartedAt.Equal(previous.StartedAt)) {
			return journal.Status{}, errors.New("后台仍在切换进程")
		}
		return current, err
	}, true)
	if err != nil {
		return status, err
	}
	shouldPause := previous.Paused && (previous.PauseUntil == nil || time.Now().Before(*previous.PauseUntil))
	if status.Paused != shouldPause || shouldPause && previous.PauseUntil != nil && (status.PauseUntil == nil || !status.PauseUntil.Equal(*previous.PauseUntil)) {
		return status, errors.New("后台已重启，但暂停状态未获确认；请运行 daylog status 检查")
	}
	return status, nil
}

func restartRecording(ctx context.Context, s *journal.Store, asJSON bool) error {
	if _, err := journal.ReadConfig(s.Root); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exe, err := installedExecutable()
	if err != nil {
		return err
	}
	_, configErr := os.Stat(service.Path(home, s.Root))
	status, err := restartWith(ctx, s.Root, restartActions{
		managed:    configErr == nil,
		status:     func() (journal.Status, error) { return journal.SendControl(s.Root, journal.Control{Op: "status"}) },
		savePause:  s.SavePause,
		clearPause: func() error { return s.SavePause(false, nil) },
		permission: ensurePermission,
		install: func() error {
			_, err := service.Install(home, s.Root, exe, service.StartsAtLogin(home, s.Root))
			return err
		},
		stop:   func() error { return stopRuntime(ctx, s.Root) },
		launch: func() error { return service.Start(home, s.Root) },
	})
	if err != nil {
		return err
	}
	if asJSON {
		return output(map[string]any{"state": "restarted", "status": status})
	}
	fmt.Println("Daylog 后台已重启，暂停与登录自启设置已保留。")
	return nil
}

func setLoginStartup(root string, login bool) error {
	if !service.Supported() {
		return errors.New("当前系统不支持开机自启（仅支持 macOS 与 Windows）")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exe, err := installedExecutable()
	if err != nil {
		return err
	}
	_, err = service.Install(home, root, exe, login)
	return err
}

func startRecording(ctx context.Context, s *journal.Store, login, asJSON bool) error {
	if _, err := journal.ReadConfig(s.Root); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exe, err := installedExecutable()
	if err != nil {
		return err
	}
	status, err := startWith(ctx, s.Root, startActions{
		permission: ensurePermission,
		clearPause: func() error { return s.SavePause(false, nil) },
		install: func() error {
			_, err := service.Install(home, s.Root, exe, login)
			return err
		},
		launch: func() error { return service.Start(home, s.Root) },
		status: func() (journal.Status, error) { return journal.SendControl(s.Root, journal.Control{Op: "status"}) },
		resume: func() error { _, err := journal.SendControl(s.Root, journal.Control{Op: "resume"}); return err },
		stop:   func() error { return stopRuntime(ctx, s.Root) },
	})
	if err != nil {
		return err
	}
	if service.StartsAtLogin(home, s.Root) != login {
		if _, err = service.Install(home, s.Root, exe, login); err != nil {
			return err
		}
	}
	startAtLogin := service.StartsAtLogin(home, s.Root)
	if asJSON {
		return output(map[string]any{"state": "running", "data_dir": s.Root, "start_at_login": startAtLogin, "status": status})
	}
	if startAtLogin {
		fmt.Println("Daylog 已在后台运行（已开启开机自启）。用 daylog today 查看今天，用 daylog stop 停止。")
	} else {
		fmt.Println("Daylog 已在后台运行（未开启开机自启）。用 daylog today 查看今天，用 daylog stop 停止。")
	}
	if cfg, cfgErr := journal.ReadConfig(s.Root); cfgErr == nil {
		p := journal.PrivacySummary(cfg)
		retention := fmt.Sprintf("原图保留 %d 天", p.RawRetentionDays)
		if p.DeleteAfterAnalysis {
			retention = "原图分析完即焚"
		}
		fmt.Printf("隐私概览：%s · %s · 已屏蔽 %d 个敏感应用、%d 个敏感标题词\n", p.Destination, retention, p.BlockedApps, p.BlockedTitleKeywords)
		fmt.Println("随时暂停：daylog pause；清理最近记录：daylog forget 15m")
		if ready, reason := journal.ProviderReadiness(cfg, apiKey(cfg)); !ready {
			fmt.Println("⚠ 提示：" + reason + "；截图会先暂存本地，运行 daylog web 配置模型后即可自动整理。")
		}
	}
	if status.Error != "" {
		fmt.Println("当前等待：" + recordingReason(status.Error))
	}
	return nil
}

func queryNativeEnvironment(ctx context.Context, root string) (native.Environment, error) {
	handled, data, err := nativeAppResult(ctx, root, []string{"doctor", "--json"})
	if !handled {
		return (native.Desktop{}).Environment(ctx)
	}
	if err != nil {
		return native.Environment{}, err
	}
	var result struct {
		Environment native.Environment `json:"environment"`
	}
	err = json.Unmarshal(data, &result)
	return result.Environment, err
}

func ensurePermission(ctx context.Context, root string) error {
	env, err := queryNativeEnvironment(ctx, root)
	if err != nil || env.Permission {
		return err
	}
	if platform.IsWindows {
		fmt.Fprintln(os.Stderr, "当前无法访问桌面截屏，请检查系统屏幕捕获或安全软件权限；完成后会自动继续。")
	} else {
		fmt.Fprintln(os.Stderr, "首次使用需要 macOS 录屏授权。请在系统设置中开启 Daylog；完成后会自动继续。")
	}
	if handled, _, err := nativeAppResult(ctx, root, []string{"permission", "--json"}); err != nil {
		return err
	} else if !handled {
		native.RequestPermission()
	}
	if err = openScreenSettings(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for {
		env, err = queryNativeEnvironment(ctx, root)
		if err == nil && env.Permission {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("尚未获得录屏授权；开启后运行 daylog start。若开关已开启，请移除旧 Daylog 条目并重新添加应用")
		case <-time.After(3 * time.Second):
		}
	}
}

func recordingReason(reason string) string {
	switch reason {
	case "screen_locked":
		return "解锁后自动继续"
	case "screen_asleep":
		return "屏幕唤醒后自动继续"
	case "low_battery":
		return "电量过低，充电后自动继续"
	case "thermal_pressure":
		return "系统温度恢复后自动继续"
	case "screen_permission_required":
		return "录屏权限尚未生效，请重新运行 daylog start"
	case "batch_seal_failed":
		return "草稿尚未封批，数据已保留；请运行 daylog doctor 检查磁盘与数据目录"
	case "queue_full":
		return "待整理记录已达上限"
	default:
		return "采集暂不可用，可运行 daylog doctor 检查"
	}
}
