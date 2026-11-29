package notion

import (
	"context"
	"strings"
	"testing"
	"time"

	"daylog/internal/exports"
)

func TestManualTodayThenMidnightAndLateUpdateUseOnePage(t *testing.T) {
	s, f := setupFake(t)
	day := sampleDay(3)
	zone, _ := time.LoadLocation(day.Timezone)
	date, _ := time.ParseInLocation("2006-01-02", day.Date, zone)
	now := date.Add(12 * time.Hour)
	engine := exports.Engine{Root: s.Settings.StateRoot(s.Root), Sink: s,
		Now: func() time.Time { return now }, Load: func(time.Time) (exports.Day, error) { return day, nil }}
	if _, err := engine.Sync(context.Background(), date, true); err != nil {
		t.Fatal(err)
	}
	var id string
	for key := range f.pages {
		id = key
	}
	if !strings.Contains(f.markdown[id], "今天尚未结束") || str(obj(obj(obj(f.pages[id]["properties"])["状态"])["select"])["name"]) != "待补齐" {
		t.Fatal("today was presented as complete")
	}
	f.markdown[id] += "\n我手写的备注，不应被删除。"
	now = date.AddDate(0, 0, 1).Add(time.Minute)
	if err := engine.RunDue(context.Background(), date, now, 90); err != nil {
		t.Fatal(err)
	}
	if f.posts != 1 || strings.Contains(f.markdown[id], "今天尚未结束") || !strings.Contains(f.markdown[id], "我手写的备注") {
		t.Fatal("midnight duplicated page, lost notes, or retained ongoing state")
	}
	if str(obj(obj(obj(f.pages[id]["properties"])["状态"])["select"])["name"]) != "已整理" {
		t.Fatal("ended day did not finalize")
	}
	day.Activities[0].Summary = "后续补齐了更详细的事实描述"
	day.SourceBatches = append(day.SourceBatches, "late-batch")
	if err := engine.RunDue(context.Background(), date, now.Add(time.Minute), 90); err != nil {
		t.Fatal(err)
	}
	if f.posts != 1 || !strings.Contains(f.markdown[id], "后续补齐了更详细的事实描述") || !strings.Contains(f.markdown[id], "我手写的备注") {
		t.Fatal("late analysis did not replace owned content")
	}
	before := f.markdown[id]
	day.SourceBatches = []string{"batch"}
	if _, err := engine.Sync(context.Background(), date, true); err == nil || f.markdown[id] != before {
		t.Fatal("manual sync shrank history after losing a source batch", err)
	}
}

func TestLostBodyResponseReconcilesWithoutDuplicateOrNotesLoss(t *testing.T) {
	s, f := setupFake(t)
	day := sampleDay(1)
	if _, err := s.Deliver(context.Background(), day); err != nil {
		t.Fatal(err)
	}
	var id string
	for key := range f.pages {
		id = key
	}
	f.markdown[id] += "\n保留的个人备注。"
	f.dropMarkdown = true
	day.Activities[0].Summary = "合成补齐描述"
	if _, err := s.Deliver(context.Background(), day); err == nil {
		t.Fatal("lost update response claimed success")
	}
	f.mu.Lock()
	patches := f.markdownPatches
	f.mu.Unlock()
	if _, err := s.Deliver(context.Background(), day); err != nil {
		t.Fatal(err)
	}
	if f.posts != 1 || f.markdownPatches != patches || !strings.Contains(f.markdown[id], "保留的个人备注") {
		t.Fatal("committed body update repeated or notes lost")
	}
}

func TestTruncatedOrUnmarkedBodyDoesNotGetOverwritten(t *testing.T) {
	s, f := setupFake(t)
	day := sampleDay(1)
	if _, err := s.Deliver(context.Background(), day); err != nil {
		t.Fatal(err)
	}
	var id string
	for key := range f.pages {
		id = key
	}
	day.Activities[0].Summary = "需要更新的内容"
	f.truncated = true
	before := f.markdown[id]
	if _, err := s.Deliver(context.Background(), day); err == nil || f.markdown[id] != before {
		t.Fatal("truncated content overwritten", err)
	}
	f.truncated = false
	f.markdown[id] = "用户自己写的页面，没有自动记录区。"
	if _, err := s.Deliver(context.Background(), day); err == nil || f.markdown[id] != "用户自己写的页面，没有自动记录区。" {
		t.Fatal("unmarked user body overwritten", err)
	}
}

func TestExplicitExistingDatabaseAndTargetIsolation(t *testing.T) {
	s, f := setupFake(t)
	selected := s.Settings.DailyDatabase
	settings, _ := NewSettings(s.Settings.ParentPage, "Asia/Shanghai", "2026-10-18")
	settings.DailyDatabase = selected
	other := &Service{Root: t.TempDir(), Settings: settings, Client: s.Client}
	if err := other.Setup(context.Background()); err != nil || len(f.databases) != 1 {
		t.Fatal("explicit compatible database was not reused", err)
	}
	before := other.Settings.StateRoot(other.Root)
	other.Settings.DailyDatabase = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if before == other.Settings.StateRoot(other.Root) {
		t.Fatal("different targets share receipts and sync progress")
	}
	f.databases[selected]["parent"] = map[string]any{"page_id": "cccccccccccccccccccccccccccccccc"}
	s.Settings.DailyDatabase = selected
	if err := s.Setup(context.Background()); err == nil {
		t.Fatal("database outside the selected parent was accepted")
	}
}

func TestRendererKeepsEvidenceBoundariesAndEscapesHeadingInjection(t *testing.T) {
	day := sampleDay(3)
	day.Activities[0].Title = "代码 task_id\n## 我的备注\n<page>"
	day.Activities[0].Summary = "参考 [文档](https://example.invalid) 与 C:\\demo；**不是完成证明**"
	day.Activities[1].Start = day.Activities[1].End
	day.Activities[1].EstimatedSeconds = 0
	day.Activities[2].DurationMethod = "legacy_model_range"
	markdown := renderDay(day) + "\n\n" + notesHeading + "\n保留。"
	if _, err := managedContent(markdown); err != nil {
		t.Fatal("activity text escaped the generated section", err)
	}
	if !strings.Contains(markdown, "持续时长未估计") || !strings.Contains(markdown, "旧版范围，未计入") || !strings.Contains(markdown, "空白不等于休息") {
		t.Fatal("estimation evidence boundary missing")
	}
}

func TestNotionReadbackLinkificationKeepsOriginalText(t *testing.T) {
	input := `\[MOCK\] 确认 \*\*字面星号\*\*、task\_id、C:\\demo 和 https://example.invalid/cache?first=1&next=two；不是完成证明。`
	actual := `\[MOCK\] 确认 \*\*字面星号\*\*、task_id、C:\\demo 和 [https://example.invalid/cache?first=1&next=two；不是完成证明。](https://example.invalid/cache?first=1&next=two；不是完成证明。)`
	if canonicalMarkdown(input) != canonicalMarkdown(actual) {
		t.Fatal("Notion native URL normalization rejected identical human text")
	}
}

func TestRebindingExistingPageWithoutLocalProofPreservesRemoteHistory(t *testing.T) {
	s, f := setupFake(t)
	day := sampleDay(2)
	day.SourceBatches = []string{"expired-batch", "batch"}
	day.Activities[0].Summary = "必须保留的较早事实"
	if _, err := s.Deliver(context.Background(), day); err != nil {
		t.Fatal(err)
	}
	var id string
	for key := range f.pages {
		id = key
	}
	before := f.markdown[id]
	other := &Service{Root: t.TempDir(), Settings: s.Settings, Client: s.Client}
	if err := other.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	day.SourceBatches, day.Activities = []string{"batch"}, day.Activities[1:]
	if _, err := other.Deliver(context.Background(), day); err == nil || !strings.Contains(err.Error(), "归属信息") || f.markdown[id] != before {
		t.Fatal("new root silently shrank existing page", err)
	}
}

func TestLostUpdateThenMissingSourceCannotShrinkCommittedBody(t *testing.T) {
	s, f := setupFake(t)
	day := sampleDay(1)
	zone, _ := time.LoadLocation(day.Timezone)
	date, _ := time.ParseInLocation("2006-01-02", day.Date, zone)
	e := exports.Engine{Root: s.Settings.StateRoot(s.Root), Sink: s, Load: func(time.Time) (exports.Day, error) { return day, nil }}
	if _, err := e.Sync(context.Background(), date, true); err != nil {
		t.Fatal(err)
	}
	var id string
	for key := range f.pages {
		id = key
	}
	day.Activities = append(day.Activities, sampleDay(2).Activities[1])
	day.Activities[1].Summary = "远端已提交但响应丢失的新事实"
	day.SourceBatches = append(day.SourceBatches, "new-batch")
	f.mu.Lock()
	f.dropMarkdown = true
	f.mu.Unlock()
	if _, err := e.Sync(context.Background(), date, true); err == nil {
		t.Fatal("response loss claimed complete")
	}
	f.mu.Lock()
	before := f.markdown[id]
	f.mu.Unlock()
	day.Activities, day.SourceBatches = day.Activities[:1], []string{"batch"}
	if _, err := e.Sync(context.Background(), date, true); err == nil || !strings.Contains(err.Error(), "不完整") {
		t.Fatal("lost-response sources were not protected", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markdown[id] != before || !strings.Contains(before, "远端已提交但响应丢失的新事实") {
		t.Fatal("committed body shrank after response loss")
	}
}

func TestMultiDeviceInterleavedTimelineAndOverlapNotes(t *testing.T) {
	c, f := fakeClient(t)
	macSettings, err := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	if err != nil {
		t.Fatal(err)
	}
	macSettings.DeviceName = "MacBook-Pro"
	mac := &Service{Root: t.TempDir(), Settings: macSettings, Client: c}
	if err = mac.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}

	winSettings, err := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	if err != nil {
		t.Fatal(err)
	}
	winSettings.DeviceName = "Windows-PC"
	winSettings.DailyDatabase = mac.Settings.DailyDatabase
	win := &Service{Root: t.TempDir(), Settings: winSettings, Client: c}
	if err = win.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}

	zone, _ := time.LoadLocation("Asia/Shanghai")
	makeDay := func(ongoing bool, items ...exports.Activity) exports.Day {
		return exports.Day{
			SchemaVersion: 1, Date: "2026-10-18", Timezone: zone.String(),
			Ongoing: ongoing, AnalyzedBatches: 1, EstimatedSeconds: 600,
			SourceBatches: []string{"batch"}, Activities: items,
		}
	}
	act := func(id, title, summary, app string, sh, sm, eh, em int) exports.Activity {
		return exports.Activity{
			ID: id, Title: title, Task: title, Category: "写代码", Summary: summary,
			Apps: []string{app}, Confidence: "medium",
			Start: time.Date(2026, 10, 18, sh, sm, 0, 0, zone),
			End:   time.Date(2026, 10, 18, eh, em, 0, 0, zone),
			EstimatedSeconds: int64(((eh*60 + em) - (sh*60 + sm)) * 60),
		}
	}

	macDay := makeDay(true,
		act("m1", "编写接口", "白天在 Mac 编写接口", "Xcode", 9, 0, 9, 10),
		act("m2", "代码评审", "下午在 Mac 评审 PR", "Safari", 14, 0, 14, 30),
	)
	if _, err = mac.Deliver(context.Background(), macDay); err != nil {
		t.Fatal(err)
	}
	var pageID string
	for id := range f.pages {
		pageID = id
	}
	f.markdown[pageID] += "\n个人手写备注，必须保留。"

	winDay := makeDay(true,
		act("w1", "运行构建", "同时在 Windows 跑构建", "PowerShell", 9, 0, 9, 10),
		act("w2", "整理文档", "晚上在 Windows 写文档", "VSCode", 20, 0, 21, 0),
	)
	if _, err = win.Deliver(context.Background(), winDay); err != nil {
		t.Fatal(err)
	}

	if len(f.pages) != 1 || f.posts != 1 {
		t.Fatalf("expected single daily page, got %d pages / %d posts", len(f.pages), f.posts)
	}
	md := f.markdown[pageID]
	for _, want := range []string{
		"**设备汇总：MacBook-Pro**",
		"**设备汇总：Windows-PC**",
		"个人手写备注，必须保留。",
		"多设备提示：与 Windows-PC 在同时段存在重叠，可能为多设备并行操作。",
		"多设备提示：与 MacBook-Pro 在同时段存在重叠，可能为多设备并行操作。",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("missing expected content %q in:\n%s", want, md)
		}
	}
	idxM1 := strings.Index(md, "### 09:00–09:10｜编写接口")
	idxW1 := strings.Index(md, "### 09:00–09:10｜运行构建")
	idxM2 := strings.Index(md, "### 14:00–14:30｜代码评审")
	idxW2 := strings.Index(md, "### 20:00–21:00｜整理文档")
	if !(idxM1 > 0 && idxM1 < idxW1 && idxW1 < idxM2 && idxM2 < idxW2) {
		t.Fatalf("activities not interleaved in insertion/time order: %d, %d, %d, %d\n%s", idxM1, idxW1, idxM2, idxW2, md)
	}
	// Non-overlapping activities must not have overlap notes.
	afterM2 := md[idxM2:idxW2]
	if strings.Contains(afterM2, overlapNotePrefix) {
		t.Fatalf("non-overlapping activity received overlap note:\n%s", afterM2)
	}

	// Mac finishes its day while Windows is still ongoing -> page stays 待补齐 and order stays stable.
	macDay.Ongoing = false
	macDay.Activities[1].Summary = "下午在 Mac 完成 PR 评审"
	if _, err = mac.Deliver(context.Background(), macDay); err != nil {
		t.Fatal(err)
	}
	if str(obj(obj(obj(f.pages[pageID]["properties"])["状态"])["select"])["name"]) != "待补齐" {
		t.Fatal("page marked finalized while Windows is still ongoing")
	}
	md = f.markdown[pageID]
	if !(strings.Index(md, "### 09:00–09:10｜编写接口") < strings.Index(md, "### 09:00–09:10｜运行构建")) {
		t.Fatal("equal-start insertion order flipped after Mac re-sync")
	}
	if !strings.Contains(md, "下午在 Mac 完成 PR 评审") || !strings.Contains(md, "晚上在 Windows 写文档") || !strings.Contains(md, "个人手写备注，必须保留。") {
		t.Fatal("Mac re-sync lost Windows content or notes")
	}

	// Windows finishes its day and moves its first activity to 10:00–10:10 -> overlap clears and page finalizes.
	winDay.Ongoing = false
	winDay.Activities[0] = act("w1", "运行构建", "上午在 Windows 跑构建", "PowerShell", 10, 0, 10, 10)
	if _, err = win.Deliver(context.Background(), winDay); err != nil {
		t.Fatal(err)
	}
	if str(obj(obj(obj(f.pages[pageID]["properties"])["状态"])["select"])["name"]) != "已整理" {
		t.Fatal("page did not finalize after all devices finished")
	}
	if strings.Contains(f.markdown[pageID], overlapNotePrefix) {
		t.Fatalf("stale overlap note remained after overlap resolved:\n%s", f.markdown[pageID])
	}
}

func TestMultiDeviceSameNameRefusesOverwrite(t *testing.T) {
	c, f := fakeClient(t)
	macSettings, _ := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	macSettings.DeviceName = "WorkPC"
	mac := &Service{Root: t.TempDir(), Settings: macSettings, Client: c}
	if err := mac.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.Deliver(context.Background(), sampleDay(1)); err != nil {
		t.Fatal(err)
	}
	var pageID string
	for id := range f.pages {
		pageID = id
	}
	before := f.markdown[pageID]

	winSettings, _ := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	winSettings.DeviceName = "WorkPC"
	winSettings.DailyDatabase = mac.Settings.DailyDatabase
	win := &Service{Root: t.TempDir(), Settings: winSettings, Client: c}
	if err := win.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := win.Deliver(context.Background(), sampleDay(1)); err == nil || !strings.Contains(err.Error(), "--device") || f.markdown[pageID] != before {
		t.Fatalf("same device name did not protect remote page: %v", err)
	}
}

func TestMultiDeviceConcurrentPatchRetriesAndMerges(t *testing.T) {
	c, f := fakeClient(t)
	macSettings, _ := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	macSettings.DeviceName = "Mac"
	mac := &Service{Root: t.TempDir(), Settings: macSettings, Client: c}
	if err := mac.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := mac.Deliver(context.Background(), sampleDay(1)); err != nil {
		t.Fatal(err)
	}

	winSettings, _ := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	winSettings.DeviceName = "Windows"
	winSettings.DailyDatabase = mac.Settings.DailyDatabase
	win := &Service{Root: t.TempDir(), Settings: winSettings, Client: c}
	if err := win.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Simulate Mac modifying the page right before Windows' PATCH lands, forcing a 400 validation_error retry.
	f.onNextMarkdownPatch = func(id string) {
		f.markdown[id] = strings.Replace(f.markdown[id], "阅读接口文档；没有执行测试的证据。", "Mac 并发更新了描述。", 1)
	}
	winDay := sampleDay(1)
	winDay.Activities[0].Title = "Windows 晚间任务"
	winDay.Activities[0].Summary = "在 Windows 上完成的任务"
	if _, err := win.Deliver(context.Background(), winDay); err != nil {
		t.Fatalf("concurrent update did not recover via retry: %v", err)
	}
	var pageID string
	for id := range f.pages {
		pageID = id
	}
	md := f.markdown[pageID]
	if !strings.Contains(md, "Mac 并发更新了描述。") || !strings.Contains(md, "在 Windows 上完成的任务") {
		t.Fatalf("concurrent merge lost one device's update:\n%s", md)
	}
}

func TestLegacyUntaggedPageJoinedBySecondDevicePreservesOriginal(t *testing.T) {
	c, f := fakeClient(t)
	legacySettings, _ := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	legacySettings.DeviceName = ""
	legacy := &Service{Root: t.TempDir(), Settings: legacySettings, Client: c}
	if err := legacy.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	legacyDay := sampleDay(1)
	legacyDay.Activities[0].Summary = "旧版无设备标记的活动"
	if _, err := legacy.Deliver(context.Background(), legacyDay); err != nil {
		t.Fatal(err)
	}

	winSettings, _ := NewSettings("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Asia/Shanghai", "2026-10-18")
	winSettings.DeviceName = "Windows"
	winSettings.DailyDatabase = legacy.Settings.DailyDatabase
	win := &Service{Root: t.TempDir(), Settings: winSettings, Client: c}
	if err := win.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	winDay := sampleDay(1)
	winDay.Activities[0].Summary = "Windows 新增活动"
	// Even if the first PATCH fails after adopting the legacy page, retrying must NOT overwrite legacy content.
	f.dropMarkdown = true
	if _, err := win.Deliver(context.Background(), winDay); err == nil {
		t.Fatal("dropped markdown patch claimed success")
	}
	winDay.Activities[0].Summary = "Windows 重试后新增活动"
	if _, err := win.Deliver(context.Background(), winDay); err != nil {
		t.Fatal(err)
	}
	var pageID string
	for id := range f.pages {
		pageID = id
	}
	md := f.markdown[pageID]
	if !strings.Contains(md, "旧版无设备标记的活动") || !strings.Contains(md, "Windows 重试后新增活动") || !strings.Contains(md, "其他设备") {
		t.Fatalf("legacy content was not preserved when second device joined and retried:\n%s", md)
	}
}
