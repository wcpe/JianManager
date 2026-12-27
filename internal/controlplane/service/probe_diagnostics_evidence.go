package service

import "regexp"

// 取证工具还支持按身份、地址和通道检索。独立的出站类型仅允许本地验证后的窗口和服务端分页字段。
type diagnosticEvidenceArgs struct {
	SinceMs            int64  `json:"sinceMs"`
	UntilMs            int64  `json:"untilMs"`
	Direction          string `json:"direction,omitempty"`
	Limit              int    `json:"limit"`
	CursorCapturedAtMs int64  `json:"cursorCapturedAtMs,omitempty"`
	CursorID           int64  `json:"cursorId,omitempty"`
}

// 仅解码四项元数据，无论探针是否记录了原始报文，都不把载荷、指纹或身份绑定到任何字段。
type diagnosticPacket struct {
	CapturedAtMs int64  `json:"capturedAtMs"`
	Direction    string `json:"direction"`
	PacketType   string `json:"packetType"`
	Length       *int   `json:"length"`
}

type diagnosticEvidencePage struct {
	Records     []diagnosticPacket `json:"records"`
	HasNextPage bool               `json:"hasNextPage"`
}

// 探针生成的是平台前缀和类短名；不能用任意字符串替代包类型。
var diagnosticPacketType = regexp.MustCompile(`^(?:(?:bukkit|bungee|velocity)\.)?[A-Z][A-Za-z0-9_$]{0,79}$`)

func (q diagnosticsQuery) evidence(call diagnosticsRPC) ProbeDiagnosticsResult {
	args := diagnosticEvidenceArgs{SinceMs: q.sinceMs, UntilMs: q.untilMs, Direction: q.direction}
	page := diagnosticEvidencePage{Records: make([]diagnosticPacket, 0, q.limit)}
	truncated := false
	emptyPage := false
	// 探针单页最多 100 条。第二次只能使用第一页的成对游标，不能由调用方指定。
	for range 2 {
		args.Limit = min(q.limit-len(page.Records), 100)
		var raw struct {
			Records                []diagnosticPacket
			HasNextPage            *bool
			NextCursorCapturedAtMs int64
			NextCursorID           int64
		}
		if reason := call(q.tool, args, &raw); reason != "" {
			return diagnosticFailure(reason)
		}
		if raw.Records == nil || raw.HasNextPage == nil {
			return diagnosticFailure(diagnosticUpstream)
		}
		emptyPage = emptyPage || len(raw.Records) == 0
		page.HasNextPage = *raw.HasNextPage || len(raw.Records) > args.Limit
		for _, record := range raw.Records[:min(len(raw.Records), args.Limit)] {
			if record.CapturedAtMs < q.sinceMs || record.CapturedAtMs > q.untilMs ||
				(record.Direction != "INGRESS" && record.Direction != "EGRESS") ||
				(q.direction != "" && record.Direction != q.direction) || record.Length == nil || *record.Length < 0 || record.PacketType == "" {
				return diagnosticFailure(diagnosticUpstream)
			}
			if !diagnosticPacketType.MatchString(record.PacketType) {
				record.PacketType = redactedDiagnostic
				truncated = true
			}
			page.Records = append(page.Records, record)
		}
		if !page.HasNextPage || len(page.Records) >= q.limit || len(raw.Records) != args.Limit {
			break
		}
		if raw.NextCursorID <= 0 || raw.NextCursorCapturedAtMs != raw.Records[len(raw.Records)-1].CapturedAtMs {
			return diagnosticFailure(diagnosticUpstream)
		}
		args.CursorCapturedAtMs, args.CursorID = raw.NextCursorCapturedAtMs, raw.NextCursorID
	}
	if emptyPage {
		// 存储不可用时探针也返回空页。任何一页空都要复核状态，避免首批有数据而后续误报仍有下一页。
		var state struct{ Available *bool }
		if reason := call("network_forensics_status", struct{}{}, &state); reason != "" {
			return diagnosticFailure(reason)
		}
		if state.Available == nil {
			return diagnosticFailure(diagnosticUpstream)
		}
		if !*state.Available {
			return diagnosticFailure(diagnosticUnavailable)
		}
		page.HasNextPage = false
	}
	return diagnosticSuccess(page, truncated || page.HasNextPage)
}
