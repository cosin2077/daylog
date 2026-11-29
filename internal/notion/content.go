package notion

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"daylog/internal/exports"
)

const recordHeading = "## Daylog 活动记录"
const notesHeading = "## 我的备注"

var markdownEscapes = strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "<", "&lt;", ">", "&gt;", "#", "\\#")
var markdownAutoLinks = regexp.MustCompile(`\[((?:\\.|[^\[\]\\\n])*)\]\((https?://[^)\n]+)\)`)

func readableText(value string) string {
	return markdownEscapes.Replace(strings.Join(strings.Fields(value), " "))
}
func readableSeconds(value int64) string {
	if value <= 0 {
		return "0秒"
	}
	hours, minutes, seconds := value/3600, value/60%60, value%60
	var parts []string
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%d小时", hours))
	}
	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%d分钟", minutes))
	}
	if seconds > 0 {
		parts = append(parts, fmt.Sprintf("%d秒", seconds))
	}
	return strings.Join(parts, "")
}
func timeLabel(at time.Time) string {
	if at.Second() != 0 {
		return at.Format("15:04:05")
	}
	return at.Format("15:04")
}

// Plain, date-local observations are the export. Model explanations are not
// promoted to confirmed time, and technical metadata stays in local state.
func renderDay(day exports.Day) string {
	return renderDayForDevice(day, "")
}

func renderDayForDevice(day exports.Day, device string) string {
	content, _ := mergeManagedContent(parsedManaged{}, day, device, true)
	return content
}

func canonicalMarkdown(value string) string {
	// Notion also linkifies bare domains and filenames such as cache.rs or
	// setup.sh. Accept only a target equal to the original text, optionally
	// prefixed with the HTTP(S) scheme supplied by Notion.
	value = markdownAutoLinks.ReplaceAllStringFunc(value, func(link string) string {
		parts := markdownAutoLinks.FindStringSubmatch(link)
		if parts[1] == parts[2] || "http://"+parts[1] == parts[2] || "https://"+parts[1] == parts[2] {
			return parts[1]
		}
		return link
	})
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	value = html.UnescapeString(strings.Join(lines, "\n"))
	var plain strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+1 < len(value) && strings.ContainsRune(`\`+"`*_[]<>#!", rune(value[i+1])) {
			i++
		}
		plain.WriteByte(value[i])
	}
	return plain.String()
}

func managedContent(markdown string) (string, error) {
	start := regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(recordHeading)+`[\t ]*$`).FindAllStringIndex(markdown, -1)
	end := regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(notesHeading)+`[\t ]*$`).FindAllStringIndex(markdown, -1)
	if len(start) != 1 || len(end) != 1 || start[0][0] >= end[0][0] {
		return "", errors.New("页面缺少唯一的 Daylog 活动记录／我的备注区域，已保留正文；请恢复这两个标题后重试")
	}
	return strings.TrimRight(markdown[start[0][0]:end[0][0]], "\n"), nil
}

func (s *Service) readManaged(ctx context.Context, pageID string) (string, error) {
	path := "/pages/" + pageID + "/markdown"
	current, err := s.Client.request(ctx, "GET", path, nil)
	if err != nil {
		return "", err
	}
	if current["truncated"] == true || len(items(current["unknown_block_ids"])) > 0 {
		return "", errors.New("Notion 正文未完整读取，已保留云端内容；请检查页面大小和访问权限")
	}
	return managedContent(str(current["markdown"]))
}

func (s *Service) syncContent(ctx context.Context, pageID string, day exports.Day, device string, hadLocalReceipt bool) (string, error) {
	path := "/pages/" + pageID + "/markdown"
	for attempt := 0; attempt < 3; attempt++ {
		old, err := s.readManaged(ctx, pageID)
		if err != nil {
			return "", err
		}
		remote := parseManagedSection(old)
		merged, status := mergeManagedContent(remote, day, device, hadLocalReceipt)
		if canonicalMarkdown(old) == canonicalMarkdown(merged) {
			return status, nil
		}
		updated, err := s.Client.request(ctx, "PATCH", path, map[string]any{
			"type": "update_content", "update_content": map[string]any{"content_updates": []any{
				map[string]any{"old_str": old, "new_str": merged},
			}},
		})
		if err != nil {
			var apiErr *Error
			if errors.As(err, &apiErr) && apiErr.Status == 400 && apiErr.Code == "validation_error" && attempt < 2 {
				continue
			}
			return "", err
		}
		if updated["truncated"] == true || len(items(updated["unknown_block_ids"])) > 0 {
			return "", errors.New("Notion 已响应写入但未返回完整正文，下次同步会重新核验")
		}
		actual, err := managedContent(str(updated["markdown"]))
		if err != nil || canonicalMarkdown(actual) != canonicalMarkdown(merged) {
			return "", errors.New("Notion 正文写入尚未完整确认，下次同步会重新核验")
		}
		return status, nil
	}
	return "", errors.New("Notion 正文并发更新冲突，请稍后重试")
}

func (c *Client) children(ctx context.Context, parent string) ([]map[string]any, error) {
	var all []map[string]any
	cursor := ""
	for {
		path := "/blocks/" + parent + "/children?page_size=100"
		if cursor != "" {
			path += "&start_cursor=" + url.QueryEscape(cursor)
		}
		data, err := c.request(ctx, "GET", path, nil)
		if err != nil {
			return nil, err
		}
		for _, item := range items(data["results"]) {
			all = append(all, obj(item))
		}
		if data["has_more"] != true {
			return all, nil
		}
		next := str(data["next_cursor"])
		if next == "" || next == cursor {
			return nil, errors.New("Notion 分页游标无效")
		}
		cursor = next
	}
}
