package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"
)

// Normalize supported natural forms before Go's parser, preserving the exact
// option spelling in errors and never echoing an option's supplied value.
func (f *commandFlags) prepare(args []string) ([]string, error) {
	var options, positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			// Allow negative relative day offsets like `daylog today -1` or `daylog report -1`.
			if f.Name() == "today" || f.Name() == "report" {
				if _, ok := parseNaturalDate(arg, time.Now()); ok {
					positionals = append(positionals, arg)
					continue
				}
			}
			key, _, equals := strings.Cut(arg, "=")
			name := strings.TrimLeft(key, "-")
			definition := f.Lookup(name)
			if definition == nil && name != "h" && name != "help" {
				var supported []string
				best, bestDist := "", 3
				f.VisitAll(func(v *flag.Flag) {
					supported = append(supported, "--"+v.Name)
					if d := editDistance(name, v.Name); d < bestDist {
						best, bestDist = v.Name, d
					}
				})
				if best != "" {
					return nil, fmt.Errorf("未知选项 %s；是否想输入 --%s？%s 支持：%s；用 daylog %s -h 查看帮助", readable(key), best, f.Name(), strings.Join(supported, "、"), f.Name())
				}
				return nil, fmt.Errorf("未知选项 %s。%s 支持：%s；用 daylog %s -h 查看帮助", readable(key), f.Name(), strings.Join(supported, "、"), f.Name())
			}
			options = append(options, arg)
			boolean := false
			if definition != nil {
				if b, ok := definition.Value.(interface{ IsBoolFlag() bool }); ok {
					boolean = b.IsBoolFlag()
				}
			}
			if definition != nil && !equals && !boolean && i+1 < len(args) {
				i++
				options = append(options, args[i])
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	if len(positionals) == 0 {
		return options, nil
	}
	if len(positionals) == 1 {
		name, value := "", ""
		if f.Name() == "analyze" {
			name, value = "batch", positionals[0]
		}
		if f.Name() == "report" {
			for _, kind := range []string{"day", "week", "month"} {
				if positionals[0] == kind {
					name, value = "period", kind
				}
			}
			if name == "" {
				if d, ok := parseNaturalDate(positionals[0], time.Now()); ok {
					name, value = "date", d
				}
			}
		}
		if f.Name() == "today" {
			if d, ok := parseNaturalDate(positionals[0], time.Now()); ok {
				name, value = "date", d
			}
		}
		if f.Name() == "pause" || f.Name() == "forget" {
			if mins, parsed, inRange := parseNaturalMinutesToken(positionals[0]); parsed {
				if !inRange {
					if f.Name() == "pause" {
						return nil, errors.New("暂停时长须为 1–1440 分钟；恢复记录请用 daylog resume")
					}
					return nil, errors.New("清理时长须为 1–1440 分钟")
				}
				name, value = "minutes", fmt.Sprintf("%d", mins)
			}
		}
		if name != "" {
			for _, option := range options {
				key, _, _ := strings.Cut(option, "=")
				if strings.TrimLeft(key, "-") == name {
					return nil, fmt.Errorf("自然写法不能与 --%s 同时使用", name)
				}
			}
			return append([]string{"--" + name, value}, options...), nil
		}
	}
	return nil, fmt.Errorf("不支持的位置参数；用 daylog %s -h 查看用法", f.Name())
}
