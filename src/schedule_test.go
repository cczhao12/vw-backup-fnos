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
