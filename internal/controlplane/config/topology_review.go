package config

import (
	"errors"
	"regexp"
	"slices"
)

// TopologyAdminReview 是运维侧批准的单个待审计划范围，不允许使用通配符。
type TopologyAdminReview struct {
	Namespace  string `mapstructure:"namespace"`
	TicketID   uint   `mapstructure:"ticket-id"`
	PlanDigest string `mapstructure:"plan-digest"`
}

var reviewDigest = regexp.MustCompile("^[a-f0-9]{64}$")

func validateTopologyAdminReviews(c BeaconConfig) error {
	seen := make(map[uint]bool)
	for _, r := range c.TopologyAdminReviews {
		if (r.Namespace != "test" && r.Namespace != "dev") || !slices.Contains(c.TopologyNamespaces, r.Namespace) {
			return errors.New("拓扑管理员自审仅适用于发布白名单内的测试或开发命名空间")
		}
		if r.TicketID == 0 || seen[r.TicketID] || !reviewDigest.MatchString(r.PlanDigest) {
			return errors.New("拓扑管理员自审需指定唯一的审批单和完整计划摘要")
		}
		seen[r.TicketID] = true
	}
	return nil
}
