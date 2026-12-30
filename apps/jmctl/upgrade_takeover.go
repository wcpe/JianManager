package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// 跨版本保活验收。实际为空指原实例已消失，非空指相同 UUID 已由其他进程代次接替。
type daemonTakeoverGap struct {
	Expected daemonIdentity  `json:"expected"`
	Actual   *daemonIdentity `json:"actual,omitempty"`
}

var errTakeoverUnknown = errors.New("尚未核实守护实例接管结果")

type upgradeTakeoverLoss struct {
	gaps []daemonTakeoverGap
}

func (e *upgradeTakeoverLoss) Error() string { return "原守护实例已退出或换代" }
func (e *upgradeTakeoverLoss) Unwrap() error { return errPartial }

func (p upgradePending) checkTakeover(actual *overviewTakeover) error {
	unknown := fmt.Errorf("%w: %w，请核对原实例记录和当前节点回执", errPartial, errTakeoverUnknown)
	if actual != nil && (actual.Unknown || len(actual.Pending) > 0 || len(actual.Failed) > 0) {
		return unknown
	}
	// 已核实运行版本、服务归属、节点身份及隧道。旧协议没有实例证据，不可能通过无限重试补齐。
	if actual == nil || actual.Daemons == nil {
		if p.Action == "rollback" || p.Phase == "restarting" || p.Daemons == nil {
			return &upgradeTakeoverLoss{}
		}
		return unknown
	}
	if validateDaemonTakeover([]daemonIdentity{}, actual) != nil {
		return unknown
	}
	if p.Daemons == nil {
		return &upgradeTakeoverLoss{}
	}
	current := make(map[string]daemonIdentity, len(actual.Daemons))
	for _, d := range actual.Daemons {
		current[d.InstanceUUID] = d
	}
	var loss upgradeTakeoverLoss
	seen := make(map[string]bool, len(p.Daemons))
	for _, d := range p.Daemons {
		// 不同预览时点之间允许 PID 被系统复用。单次预览仍严格检查 PID 和实例标识唯一。
		if seen[d.InstanceUUID] || validateDaemonIdentities([]daemonIdentity{d}) != nil {
			return unknown
		}
		seen[d.InstanceUUID] = true
		now, ok := current[d.InstanceUUID]
		if !ok {
			loss.gaps = append(loss.gaps, daemonTakeoverGap{Expected: d})
		} else if now != d {
			loss.gaps = append(loss.gaps, daemonTakeoverGap{Expected: d, Actual: &now})
		}
	}
	if len(loss.gaps) == 0 && !p.LegacyEvidence {
		return nil
	}
	return &loss
}

// 中断后再次停机也要保留最初的预期，不得用空预览覆盖已丢失的实例。
func (p *upgradePending) mergeDaemons(values []daemonIdentity) error {
	if values == nil {
		p.LegacyEvidence = true
		return nil
	}
	if err := validateDaemonIdentities(values); err != nil {
		return err
	}
	if p.Daemons == nil {
		p.LegacyEvidence = true
	}
	merged := slices.Clone(p.Daemons)
	seen := make(map[string]bool, len(p.Daemons))
	for _, v := range p.Daemons {
		seen[v.InstanceUUID] = true
	}
	for _, v := range values {
		if !seen[v.InstanceUUID] {
			merged = append(merged, v)
		}
	}
	p.Daemons = merged
	return nil
}

func upgradeGapNotice(id, worker string, gaps []daemonTakeoverGap) string {
	if len(gaps) == 0 {
		return fmt.Sprintf("操作 %q 的节点 %q 已核实程序和节点身份，但旧切换记录或旧版本回执缺少守护实例证据，无法验证原实例是否保活。请核对实例状态与日志。", id, worker)
	}
	ids := make([]string, 0, len(gaps))
	for _, g := range gaps {
		ids = append(ids, fmt.Sprintf("%q（原代次 %q）", g.Expected.InstanceUUID, g.Expected.Generation))
	}
	return fmt.Sprintf("操作 %q 的节点 %q 未保留以下实例的原进程代次，请核对实例状态与日志 %s。", id, worker, strings.Join(ids, "、"))
}

// 已确认运行版本与当前接管集合，却无法再恢复消失的进程。登记真实程序状态，
// 明示业务损失并中断本批后续组件，不设置永远无法满足的原代次待办。
func (p upgradePending) reportLoss(t componentTarget, phase string, loss *upgradeTakeoverLoss) error {
	if err := p.writeCheckpoint(t, phase, loss); err != nil {
		return errors.Join(loss, err)
	}
	return fmt.Errorf("%w: 程序版本已登记，后续组件暂停。%s", errPartial, upgradeGapNotice(p.ID, t.Worker, loss.gaps))
}
