package main

import (
	"testing"
	"time"
)

func TestScheduleDue(t *testing.T) {
	// 2026-12-17 是星期四
	thu := time.Date(2026, 12, 17, 3, 0, 0, 0, time.Local)

	if !scheduleDue(Config{ScheduleFreq: "daily", ScheduleDay: 1}, thu) {
		t.Error("daily 应在任意一天触发")
	}
	if !scheduleDue(Config{ScheduleFreq: "weekly", ScheduleDay: 4}, thu) {
		t.Error("weekly 周四应在 weekday=4 触发")
	}
	if scheduleDue(Config{ScheduleFreq: "weekly", ScheduleDay: 3}, thu) {
		t.Error("weekly 周三不应在周四触发")
	}
	if !scheduleDue(Config{ScheduleFreq: "monthly", ScheduleDay: 17}, thu) {
		t.Error("monthly 17号应在 12-17 触发")
	}
	if scheduleDue(Config{ScheduleFreq: "monthly", ScheduleDay: 16}, thu) {
		t.Error("monthly 16号不应在 12-17 触发")
	}
	// 2月只有28天，设31号应按当月最后一天执行
	feb28 := time.Date(2026, 2, 28, 3, 0, 0, 0, time.Local)
	if !scheduleDue(Config{ScheduleFreq: "monthly", ScheduleDay: 31}, feb28) {
		t.Error("monthly 31号在2月应回退到 2-28")
	}
}

func TestScheduleShouldRun(t *testing.T) {
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.Local) }
	// 2026-12-17 是星期四
	base := Config{ScheduleEnabled: true, ScheduleFreq: "daily", ScheduleDay: 1, ScheduleTime: "03:00"}

	if scheduleShouldRun(base, day(17, 2, 59)) {
		t.Error("03:00 之前不应触发")
	}
	if !scheduleShouldRun(base, day(17, 3, 0)) {
		t.Error("到点应触发")
	}
	// 漏跑补偿：当天下午开机（LastRunAt 昨天）→ 应补跑
	base.LastRunAt = day(16, 3, 0).Format(time.RFC3339)
	if !scheduleShouldRun(base, day(17, 8, 30)) {
		t.Error("昨天跑过、今天已到点 → 应补跑")
	}
	// 今天已跑过（成功或失败）→ 不重复
	base.LastRunAt = day(17, 3, 1).Format(time.RFC3339)
	if scheduleShouldRun(base, day(17, 8, 30)) {
		t.Error("今天已跑过不应再触发")
	}
	// 停用 → 不触发
	b2 := Config{ScheduleEnabled: false, ScheduleFreq: "daily", ScheduleTime: "03:00"}
	if scheduleShouldRun(b2, day(17, 9, 0)) {
		t.Error("停用不应触发")
	}
	// 每周：周四计划在周四补跑；周五不触发
	b3 := Config{ScheduleEnabled: true, ScheduleFreq: "weekly", ScheduleDay: 4, ScheduleTime: "03:00"}
	if !scheduleShouldRun(b3, day(17, 9, 0)) {
		t.Error("周四计划日 9 点应补跑")
	}
	if scheduleShouldRun(b3, day(18, 9, 0)) {
		t.Error("周五非计划日不应触发")
	}
}
