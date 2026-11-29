package notion

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"daylog/internal/exports"
)

const deviceSummaryPrefix = "**设备汇总："
const deviceSummarySuffix = "**"
const overlapNotePrefix = "多设备提示："

var activityHeadingPattern = regexp.MustCompile(`^### (\d{2}:\d{2}(?::\d{2})?)(?:–(\d{2}:\d{2}(?::\d{2})?))?｜`)
var activityDevicePattern = regexp.MustCompile(`(?m)^类别：[^\n]*；设备：([^。\n]+)。`)
var pendingSummaryPattern = regexp.MustCompile(`待补齐 (\d+) 段（其中失败 (\d+) 段），未封批图片 (\d+) 张`)

type deviceSummary struct {
	device      string
	canonDevice string
	body        string
	provisional bool
}

type timelineActivity struct {
	device      string
	canonDevice string
	startSec    int
	endSec      int
	hasTime     bool
	seq         int
	body        string
}

type parsedManaged struct {
	summaries  []deviceSummary
	activities []timelineActivity
}

func (p parsedManaged) hasDevice(canon string) bool {
	for _, s := range p.summaries {
		if s.canonDevice == canon {
			return true
		}
	}
	for _, a := range p.activities {
		if a.canonDevice == canon {
			return true
		}
	}
	return false
}

func (p parsedManaged) hasOnlyDevice(canon string) bool {
	if len(p.summaries) == 0 && len(p.activities) == 0 {
		return false
	}
	for _, s := range p.summaries {
		if s.canonDevice != canon {
			return false
		}
	}
	for _, a := range p.activities {
		if a.canonDevice != canon {
			return false
		}
	}
	return true
}

func summaryIsProvisional(text string) bool {
	if strings.Contains(text, "今天尚未结束") {
		return true
	}
	if m := pendingSummaryPattern.FindStringSubmatch(text); len(m) == 4 {
		for _, part := range m[1:] {
			if n, err := strconv.Atoi(part); err == nil && n > 0 {
				return true
			}
		}
	}
	return false
}

func parseClockSeconds(raw string) (int, bool) {
	parts := strings.Split(raw, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	sec := 0
	var err3 error
	if len(parts) == 3 {
		sec, err3 = strconv.Atoi(parts[2])
	}
	if err1 != nil || err2 != nil || err3 != nil || h < 0 || h > 23 || m < 0 || m > 59 || sec < 0 || sec > 59 {
		return 0, false
	}
	return h*3600 + m*60 + sec, true
}

func stripOverlapNote(block string) string {
	lines := strings.Split(strings.ReplaceAll(block, "\r\n", "\n"), "\n")
	var kept []string
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), overlapNotePrefix) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func parseManagedSection(managed string) parsedManaged {
	text := strings.ReplaceAll(managed, "\r\n", "\n")
	lines := strings.Split(text, "\n")

	type rawBlock struct {
		kind  string // "preamble", "summary", "activity"
		lines []string
	}
	var blocks []rawBlock
	current := rawBlock{kind: "preamble"}
	flush := func() {
		if len(current.lines) > 0 {
			blocks = append(blocks, current)
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, deviceSummaryPrefix) && strings.HasSuffix(trimmed, deviceSummarySuffix):
			flush()
			current = rawBlock{kind: "summary", lines: []string{line}}
		case strings.HasPrefix(trimmed, "### "):
			flush()
			current = rawBlock{kind: "activity", lines: []string{line}}
		default:
			current.lines = append(current.lines, line)
		}
	}
	flush()

	var result parsedManaged
	seq := 0
	for _, blk := range blocks {
		switch blk.kind {
		case "preamble":
			// Preserve any legacy untagged summary paragraphs (before #### 设备汇总： existed).
			var legacy []string
			provisional := false
			for _, line := range blk.lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || trimmed == recordHeading {
					continue
				}
				if strings.HasPrefix(trimmed, "记录日期：") {
					if strings.Contains(trimmed, "今天尚未结束") {
						provisional = true
					}
					continue
				}
				legacy = append(legacy, trimmed)
			}
			if len(legacy) > 0 {
				body := strings.Join(legacy, "\n\n")
				if provisional && !strings.Contains(body, "今天尚未结束") {
					body = "今天尚未结束，本设备为当前已有记录，之后会继续补齐。\n\n" + body
				}
				result.summaries = append(result.summaries, deviceSummary{
					device:      "",
					canonDevice: "",
					body:        body,
					provisional: provisional || summaryIsProvisional(body),
				})
			}
		case "summary":
			first := strings.TrimSpace(blk.lines[0])
			rawDevice := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(first, deviceSummaryPrefix), deviceSummarySuffix))
			canon := canonicalMarkdown(rawDevice)
			body := strings.TrimSpace(strings.Join(blk.lines, "\n"))
			result.summaries = append(result.summaries, deviceSummary{
				device:      canon,
				canonDevice: canon,
				body:        body,
				provisional: summaryIsProvisional(body),
			})
		case "activity":
			cleanBody := stripOverlapNote(strings.Join(blk.lines, "\n"))
			first := strings.TrimSpace(blk.lines[0])
			startSec, endSec, hasTime := 0, 0, false
			if m := activityHeadingPattern.FindStringSubmatch(first); len(m) >= 2 {
				if s, ok := parseClockSeconds(m[1]); ok {
					startSec, endSec, hasTime = s, s, true
					if len(m) >= 3 && m[2] != "" {
						if e, ok := parseClockSeconds(m[2]); ok {
							if e < s {
								e = 24 * 3600
							}
							endSec = e
						}
					}
				}
			}
			device := ""
			if m := activityDevicePattern.FindStringSubmatch(cleanBody); len(m) == 2 {
				device = canonicalMarkdown(m[1])
			}
			result.activities = append(result.activities, timelineActivity{
				device:      device,
				canonDevice: device,
				startSec:    startSec,
				endSec:      endSec,
				hasTime:     hasTime,
				seq:         seq,
				body:        cleanBody,
			})
			seq++
		}
	}
	return result
}

func dayIsProvisional(day exports.Day) bool {
	return day.Ongoing || day.PendingBatches > 0 || day.FailedBatches > 0 || day.DraftFrames > 0
}

func renderDeviceSummary(day exports.Day, device string) string {
	var b strings.Builder
	if device != "" {
		fmt.Fprintf(&b, "%s%s%s", deviceSummaryPrefix, readableText(device), deviceSummarySuffix)
		if day.Ongoing {
			b.WriteString("\n\n今天尚未结束，本设备为当前已有记录，之后会继续补齐。")
		}
		fmt.Fprintf(&b, "\n\n已整理 %d 段，%d 条活动；待补齐 %d 段（其中失败 %d 段），未封批图片 %d 张。", day.AnalyzedBatches, len(day.Activities), day.PendingBatches, day.FailedBatches, day.DraftFrames)
	} else {
		fmt.Fprintf(&b, "已整理 %d 段，%d 条活动；待补齐 %d 段（其中失败 %d 段），未封批图片 %d 张。", day.AnalyzedBatches, len(day.Activities), day.PendingBatches, day.FailedBatches, day.DraftFrames)
	}
	if day.WorkTime.Available {
		fmt.Fprintf(&b, "\n\n电脑工作估时：%s；已归类任务 %s，仅能确定应用 %s，其他未归类 %s。仅应用和其他未归类都已计入工作估时，不代表已确认具体任务；这里只统计已整理来源。按采集时的无输入阈值处理离开，锁屏、息屏及休眠不计工作，采集异常不推断为离开。", readableSeconds(day.WorkTime.EstimatedSeconds), readableSeconds(day.WorkTime.ClassifiedSeconds), readableSeconds(day.WorkTime.AppAttributedSeconds), readableSeconds(day.WorkTime.OtherUnclassifiedSeconds))
	}
	fmt.Fprintf(&b, "\n\n已归类活动估时：%s；其中插值 %s、邻接推断 %s，均已包含在已归类估时中，不应再次相加。任务估时缺口 %s；旧版范围覆盖 %s 单列。采集空白不等于休息，估时不等于确认工时。", readableSeconds(day.EstimatedSeconds), readableSeconds(day.InterpolatedSeconds), readableSeconds(day.InferredSeconds), readableSeconds(day.UnknownSeconds), readableSeconds(day.LegacyCoverageSeconds))
	return b.String()
}

func renderActivity(a exports.Activity, device string) string {
	var b strings.Builder
	when := timeLabel(a.Start)
	if a.End.After(a.Start) {
		when += "–" + timeLabel(a.End)
	}
	fmt.Fprintf(&b, "### %s｜%s", when, readableText(a.Title))
	if a.Summary != "" {
		fmt.Fprintf(&b, "\n\n%s", readableText(a.Summary))
	}
	if a.Task != "" && a.Task != a.Title {
		fmt.Fprintf(&b, "\n\n任务：%s。", readableText(a.Task))
	}
	if device != "" {
		fmt.Fprintf(&b, "\n\n类别：%s；应用：%s；设备：%s。", readableText(a.Category), readableText(strings.Join(a.Apps, "、")), readableText(device))
	} else {
		fmt.Fprintf(&b, "\n\n类别：%s；应用：%s。", readableText(a.Category), readableText(strings.Join(a.Apps, "、")))
	}
	switch {
	case a.DurationMethod == "legacy_model_range":
		b.WriteString("旧版范围，未计入新的观察估时。")
	case a.EstimatedSeconds == 0:
		b.WriteString("持续时长未估计；单个观察点不分配时长。")
	default:
		fmt.Fprintf(&b, "估计投入 %s。", readableSeconds(a.EstimatedSeconds))
	}
	if len(a.Spans) > 1 || a.InferredSeconds > 0 || a.InterpolatedSeconds > 0 {
		var parts []string
		for _, span := range a.Spans {
			part := timeLabel(span.Start) + "–" + timeLabel(span.End)
			if span.Inferred {
				part += "（邻接推断）"
			} else if span.Interpolated {
				part += "（关键帧插值）"
			}
			parts = append(parts, part)
		}
		fmt.Fprintf(&b, "\n\n估时区间：%s。", strings.Join(parts, "、"))
	}
	if len(a.Actions) > 0 {
		fmt.Fprintf(&b, "\n\n具体动作：%s。", readableText(strings.Join(a.Actions, "；")))
	}
	if a.Confidence == "low" {
		b.WriteString("\n\n本条活动判断的置信度较低。")
	}
	if len(a.Uncertainties) > 0 {
		fmt.Fprintf(&b, "\n\n不确定性：%s", readableText(strings.Join(a.Uncertainties, "；")))
	}
	return b.String()
}

func activitiesOverlap(a, b timelineActivity) bool {
	if !a.hasTime || !b.hasTime || a.canonDevice == b.canonDevice {
		return false
	}
	if a.endSec > a.startSec && b.endSec > b.startSec {
		return a.startSec < b.endSec && b.startSec < a.endSec
	}
	return a.startSec <= b.endSec && b.startSec <= a.endSec
}

func displayDeviceName(canon string) string {
	if canon == "" {
		return "其他设备"
	}
	return readableText(canon)
}

func mergeManagedContent(remote parsedManaged, day exports.Day, device string, hadLocalReceipt bool) (string, string) {
	myKey := canonicalMarkdown(device)
	replaceLegacy := hadLocalReceipt && myKey != "" && !remote.hasDevice(myKey) && remote.hasOnlyDevice("")
	isMine := func(canon string) bool {
		if canon == myKey {
			return true
		}
		return replaceLegacy && canon == ""
	}

	localSummary := deviceSummary{
		device:      myKey,
		canonDevice: myKey,
		body:        renderDeviceSummary(day, device),
		provisional: dayIsProvisional(day),
	}

	var summaries []deviceSummary
	inserted := false
	for _, s := range remote.summaries {
		if isMine(s.canonDevice) {
			if !inserted {
				summaries = append(summaries, localSummary)
				inserted = true
			}
			continue
		}
		summaries = append(summaries, s)
	}
	if !inserted {
		summaries = append(summaries, localSummary)
	}

	// Device rank preserves first-inserted order across re-syncs.
	deviceRank := map[string]int{}
	for idx, s := range summaries {
		if _, ok := deviceRank[s.canonDevice]; !ok {
			deviceRank[s.canonDevice] = idx
		}
	}
	rankOf := func(canon string) int {
		if r, ok := deviceRank[canon]; ok {
			return r
		}
		r := len(deviceRank)
		deviceRank[canon] = r
		return r
	}

	var activities []timelineActivity
	for _, a := range remote.activities {
		if isMine(a.canonDevice) {
			continue
		}
		rankOf(a.canonDevice)
		activities = append(activities, a)
	}
	for i, a := range day.Activities {
		startSec := a.Start.Hour()*3600 + a.Start.Minute()*60 + a.Start.Second()
		endSec := startSec
		if a.End.After(a.Start) {
			endSec = a.End.Hour()*3600 + a.End.Minute()*60 + a.End.Second()
			if a.End.Day() != a.Start.Day() || endSec < startSec {
				endSec = 24 * 3600
			}
		}
		activities = append(activities, timelineActivity{
			device:      myKey,
			canonDevice: myKey,
			startSec:    startSec,
			endSec:      endSec,
			hasTime:     true,
			seq:         i,
			body:        renderActivity(a, device),
		})
	}

	sort.SliceStable(activities, func(i, j int) bool {
		a, b := activities[i], activities[j]
		if a.hasTime != b.hasTime {
			return a.hasTime
		}
		if a.startSec != b.startSec {
			return a.startSec < b.startSec
		}
		if a.canonDevice != b.canonDevice {
			return rankOf(a.canonDevice) < rankOf(b.canonDevice)
		}
		return a.seq < b.seq
	})

	// Annotate overlapping intervals from different devices.
	for i := range activities {
		var peers []string
		seen := map[string]bool{}
		for j := range activities {
			if i == j || !activitiesOverlap(activities[i], activities[j]) {
				continue
			}
			peer := displayDeviceName(activities[j].canonDevice)
			if !seen[peer] {
				seen[peer] = true
				peers = append(peers, peer)
			}
		}
		if len(peers) > 0 {
			activities[i].body += "\n\n" + overlapNotePrefix + "与 " + strings.Join(peers, "、") + " 在同时段存在重叠，可能为多设备并行操作。"
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n记录日期：%s；时区：%s。", recordHeading, day.Date, readableText(day.Timezone))
	if device == "" && len(summaries) == 1 && summaries[0].canonDevice == "" && day.Ongoing {
		b.WriteString("今天尚未结束，本页为当前已有记录，之后会继续补齐。")
	}
	for _, s := range summaries {
		if strings.TrimSpace(s.body) != "" {
			b.WriteString("\n\n")
			b.WriteString(strings.TrimSpace(s.body))
		}
	}
	for _, a := range activities {
		b.WriteString("\n\n")
		b.WriteString(strings.TrimSpace(a.body))
	}

	status := "已整理"
	for _, s := range summaries {
		if s.provisional {
			status = "待补齐"
			break
		}
	}
	return b.String(), status
}
