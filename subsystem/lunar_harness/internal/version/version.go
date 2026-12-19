// Package version 是项目唯一版本源。
//
// 版本号格式固定为 YY.MMDD.HHmm（年.月日.时分），例如 26.1122.1230。
// 正式构建由 build.ps1 在编译时生成该值，并通过
//
//	-ldflags "-X LunarSubsystem/LunarHarness/internal/version.buildVersion=..."
//
// 注入；OpenAPI 生成器在同一次构建中接收同一个值。安卓子系统（subsystem/lunar_android）
// 使用同一版本号格式，由它自己的 build.ps1 注入 Gradle。
//
// 未注入时使用合法占位值，保证 go test / go run 仍可启动。
package version

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// buildVersion 由编译脚本注入；不要直接修改这个默认值来发版。
var buildVersion = "00.0101.0000"

const scheme = "YY.MMDD.HHmm"

func init() {
	if err := Validate(buildVersion); err != nil {
		panic("internal/version: 构建版本号无效: " + err.Error())
	}
}

// String 返回项目版本号，如 26.1122.1230。
func String() string { return buildVersion }

// Scheme 返回版本格式说明，如 YY.MMDD.HHmm。
func Scheme() string { return scheme }

// Tag 返回版本管理器使用的 tag，如 v26.1122.1230。
func Tag() string { return "v" + buildVersion }

// Code 返回按版本号换算的整数版本号（与安卓 versionCode 同一算法）。
//
// 计算方式：yy*10_000_000 + 当年第几天*10_000 + hhmm。
// 该值在 2000-2099 年内单调递增，且远小于 Android versionCode 的 32 位上限。
func Code() int {
	code, err := codeOf(buildVersion)
	if err != nil {
		return 0
	}
	return code
}

// Compare 按版本号数值比较两个版本，返回 -1 / 0 / 1。
// 无法解析的输入退化为字符串比较。
func Compare(a, b string) int {
	codeA, errA := codeOf(a)
	codeB, errB := codeOf(b)
	if errA != nil || errB != nil {
		return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	switch {
	case codeA < codeB:
		return -1
	case codeA > codeB:
		return 1
	default:
		return 0
	}
}

// Parse 校验版本号并返回年月日时分。
func Parse(value string) (year, month, day, hour, minute int, err error) {
	yy, mm, dd, hhmm, err := parse(value)
	if err != nil {
		return 0, 0, 0, 0, 0, err
	}
	return 2000 + yy, mm, dd, hhmm / 100, hhmm % 100, nil
}

// Validate 校验版本号是否符合 YY.MMDD.HHmm。
func Validate(value string) error {
	_, _, _, _, err := parse(value)
	return err
}

// codeOf 把版本号换算为 Android versionCode。
func codeOf(value string) (int, error) {
	yy, mm, dd, hhmm, err := parse(value)
	if err != nil {
		return 0, err
	}
	dayOfYear := time.Date(2000+yy, time.Month(mm), dd, 0, 0, 0, 0, time.UTC).YearDay()
	return yy*10_000_000 + dayOfYear*10_000 + hhmm, nil
}

// parse 解析 YY.MMDD.HHmm，并校验年月日与时分。
func parse(value string) (year, month, day, hourMinute int, err error) {
	rawValue := strings.TrimPrefix(strings.TrimSpace(value), "v")
	parts := strings.Split(rawValue, ".")
	if len(parts) != 3 || len(parts[0]) != 2 || len(parts[1]) != 4 || len(parts[2]) != 4 {
		return 0, 0, 0, 0, fmt.Errorf("版本号 %q 不符合 YY.MMDD.HHmm", value)
	}
	yy, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("版本号 %q 的年份无效", value)
	}
	mmdd, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("版本号 %q 的月日无效", value)
	}
	hhmm, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("版本号 %q 的时分无效", value)
	}
	month, day = mmdd/100, mmdd%100
	hour, minute := hhmm/100, hhmm%100
	stamp := time.Date(2000+yy, time.Month(month), day, hour, minute, 0, 0, time.UTC)
	if stamp.Year() != 2000+yy || int(stamp.Month()) != month || stamp.Day() != day ||
		stamp.Hour() != hour || stamp.Minute() != minute {
		return 0, 0, 0, 0, fmt.Errorf("版本号 %q 不是有效日期时间", value)
	}
	return yy, month, day, hhmm, nil
}
