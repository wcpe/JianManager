package service

import (
	"fmt"
	"strings"
)

// ValidateCommandScheduleBarrierProfile 校验配置 barrier 的 spike profile 与命令计划兼容。
// 代表 occurrence 固定取全量展开排序后基础时间为 0 的第一项。
func ValidateCommandScheduleBarrierProfile(profile *BotLoadProfile, scheduleSnap string) (*CommandScheduleOccurrence, error) {
	if !ProfileHasBarrier(profile) {
		return nil, nil
	}
	if strings.TrimSpace(scheduleSnap) == "" {
		return nil, fmt.Errorf("%w: 配置 barrier 时必须同时提供 commandSchedule", ErrBotLoadProfileInvalid)
	}
	plan, err := parseSessionCommandSchedulePlan(scheduleSnap)
	if err != nil {
		return nil, err
	}
	first, ok := firstCommandScheduleOccurrenceAtZero(plan)
	if !ok {
		return nil, fmt.Errorf("%w: 配置 barrier 时 commandSchedule 必须包含至少一个基础 atMs=0 occurrence", ErrBotLoadProfileInvalid)
	}
	return first, nil
}

func firstCommandScheduleOccurrenceAtZero(plan *CommandSchedulePlan) (*CommandScheduleOccurrence, bool) {
	if plan == nil {
		return nil, false
	}
	for index := range plan.Occurrences {
		if plan.Occurrences[index].BaseAtMS == 0 {
			return &plan.Occurrences[index], true
		}
	}
	return nil, false
}
