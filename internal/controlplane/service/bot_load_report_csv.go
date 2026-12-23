package service

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"
)

const (
	reportCSVSection = iota
	reportCSVRunUUID
	reportCSVStageIndex
	reportCSVKey
	reportCSVID
	reportCSVNodeID
	reportCSVNodeUUID
	reportCSVBotUUID
	reportCSVCommandID
	reportCSVStatus
	reportCSVVerdict
	reportCSVReasonState
	reportCSVExpected
	reportCSVActual
	reportCSVUnit
	reportCSVCount
	reportCSVPlanned
	reportCSVSent
	reportCSVFailed
	reportCSVTimedOut
	reportCSVCancelled
	reportCSVP50MS
	reportCSVP95MS
	reportCSVP99MS
	reportCSVStartedAt
	reportCSVEndedAt
	reportCSVOccurredAt
	reportCSVErrorCode
	reportCSVMessage
	reportCSVValueJSON
	reportCSVColumnCount
)

var botLoadReportCSVHeader = []string{
	"section", "run_uuid", "stage_index", "key", "id", "node_id", "node_uuid", "bot_uuid",
	"command_id", "status", "verdict", "reason_state", "expected", "actual", "unit", "count",
	"planned", "sent", "failed", "timed_out", "cancelled", "p50_ms", "p95_ms", "p99_ms",
	"started_at", "ended_at", "occurred_at", "error_code", "message", "value_json",
}

func renderBotLoadReportCSV(rep *BotLoadReportJSON) ([]byte, error) {
	if rep == nil {
		return nil, errors.New("报告为空")
	}
	if len(botLoadReportCSVHeader) != reportCSVColumnCount {
		return nil, errors.New("报告 CSV 表头列数与映射不一致")
	}
	var buffer bytes.Buffer
	buffer.WriteString("\ufeff")
	writer := csv.NewWriter(&buffer)
	writer.UseCRLF = true
	if err := writer.Write(botLoadReportCSVHeader); err != nil {
		return nil, fmt.Errorf("写入报告 CSV 表头失败: %w", err)
	}
	write := func(row []string) error {
		if len(row) != reportCSVColumnCount {
			return fmt.Errorf("报告 CSV 行列数错误: %d", len(row))
		}
		if err := writer.Write(row); err != nil {
			return fmt.Errorf("写入报告 CSV 行失败: %w", err)
		}
		return nil
	}
	newRow := func(section string) []string {
		row := make([]string, reportCSVColumnCount)
		row[reportCSVSection] = section
		row[reportCSVRunUUID] = rep.Run.UUID
		return row
	}

	summaryJSON, err := canonicalReportJSON(map[string]any{
		"run": rep.Run, "maxStableBots": rep.MaxStableBots,
	})
	if err != nil {
		return nil, fmt.Errorf("序列化报告 summary 失败: %w", err)
	}
	summaryRow := newRow("summary")
	summaryRow[reportCSVKey] = "run"
	summaryRow[reportCSVStatus] = rep.Run.RunState
	summaryRow[reportCSVVerdict] = rep.Run.Verdict
	summaryRow[reportCSVActual] = strconv.Itoa(rep.MaxStableBots)
	summaryRow[reportCSVUnit] = "count"
	summaryRow[reportCSVValueJSON] = summaryJSON
	if err := write(summaryRow); err != nil {
		return nil, err
	}

	stages := append([]BotLoadStageReport(nil), rep.Stages...)
	sort.SliceStable(stages, func(i, j int) bool { return stages[i].StageIndex < stages[j].StageIndex })
	for _, stage := range stages {
		value, err := canonicalReportJSON(stage)
		if err != nil {
			return nil, fmt.Errorf("序列化 stage %d 失败: %w", stage.StageIndex, err)
		}
		row := newRow("stage")
		row[reportCSVStageIndex] = strconv.Itoa(stage.StageIndex)
		row[reportCSVKey] = "stage"
		row[reportCSVStatus] = stage.State
		row[reportCSVVerdict] = stage.Verdict
		row[reportCSVStartedAt] = formatReportTime(stage.StartedAt)
		row[reportCSVEndedAt] = formatReportTime(stage.EndedAt)
		row[reportCSVValueJSON] = value
		if err := write(row); err != nil {
			return nil, err
		}
	}

	runReasons := sortedReportReasons(rep.VerdictReasons)
	for _, reason := range runReasons {
		if err := writeReportReasonRow(write, newRow("verdict_reason"), nil, reason); err != nil {
			return nil, err
		}
	}
	for _, stage := range stages {
		reasons := sortedReportReasons(stage.VerdictReasons)
		for _, reason := range reasons {
			index := stage.StageIndex
			if err := writeReportReasonRow(write, newRow("verdict_reason"), &index, reason); err != nil {
				return nil, err
			}
		}
	}

	for _, category := range AllBotLoadFailureCategories {
		row := newRow("failure_summary")
		row[reportCSVKey] = string(category)
		row[reportCSVCount] = strconv.Itoa(rep.Failures.Summary[string(category)])
		if err := write(row); err != nil {
			return nil, err
		}
	}

	failures := append([]BotLoadFailureView(nil), rep.Failures.Items...)
	sort.SliceStable(failures, func(i, j int) bool {
		left, leftErr := time.Parse(time.RFC3339Nano, failures[i].OccurredAt)
		right, rightErr := time.Parse(time.RFC3339Nano, failures[j].OccurredAt)
		if leftErr == nil && rightErr == nil && !left.Equal(right) {
			return left.Before(right)
		}
		if failures[i].OccurredAt != failures[j].OccurredAt {
			return failures[i].OccurredAt < failures[j].OccurredAt
		}
		return failures[i].ID < failures[j].ID
	})
	for _, failure := range failures {
		value, err := canonicalReportJSON(failure)
		if err != nil {
			return nil, fmt.Errorf("序列化 failure %s 失败: %w", failure.ID, err)
		}
		row := newRow("failure")
		row[reportCSVID] = failure.ID
		if failure.ExecutorNodeID != nil {
			row[reportCSVNodeID] = strconv.FormatUint(uint64(*failure.ExecutorNodeID), 10)
		}
		row[reportCSVBotUUID] = failure.BotUUID
		row[reportCSVCommandID] = failure.CommandID
		row[reportCSVStatus] = failure.Category
		row[reportCSVOccurredAt] = failure.OccurredAt
		row[reportCSVErrorCode] = failure.ErrorCode
		row[reportCSVMessage] = failure.Message
		row[reportCSVValueJSON] = value
		if err := write(row); err != nil {
			return nil, err
		}
	}

	executors := append([]BotLoadExecutorReport(nil), rep.Executors...)
	sort.SliceStable(executors, func(i, j int) bool {
		if executors[i].NodeID != executors[j].NodeID {
			return executors[i].NodeID < executors[j].NodeID
		}
		return executors[i].NodeUUID < executors[j].NodeUUID
	})
	for _, executor := range executors {
		value, err := canonicalReportJSON(executor)
		if err != nil {
			return nil, fmt.Errorf("序列化 executor %d 失败: %w", executor.NodeID, err)
		}
		row := newRow("executor")
		row[reportCSVNodeID] = strconv.FormatUint(uint64(executor.NodeID), 10)
		row[reportCSVNodeUUID] = executor.NodeUUID
		row[reportCSVStatus] = executor.Health
		row[reportCSVActual] = strconv.Itoa(executor.PeakActiveBots)
		row[reportCSVUnit] = "count"
		row[reportCSVValueJSON] = value
		if err := write(row); err != nil {
			return nil, err
		}
	}

	commandIDs := make([]string, 0, len(rep.Commands))
	for commandID := range rep.Commands {
		commandIDs = append(commandIDs, commandID)
	}
	sort.Strings(commandIDs)
	for _, commandID := range commandIDs {
		command := rep.Commands[commandID]
		value, err := canonicalReportJSON(command)
		if err != nil {
			return nil, fmt.Errorf("序列化 command %s 失败: %w", commandID, err)
		}
		row := newRow("command")
		row[reportCSVKey] = commandID
		row[reportCSVCommandID] = commandID
		row[reportCSVPlanned] = strconv.Itoa(command.Planned)
		row[reportCSVSent] = strconv.Itoa(command.Sent)
		row[reportCSVFailed] = strconv.Itoa(command.Failed)
		row[reportCSVTimedOut] = strconv.Itoa(command.TimedOut)
		row[reportCSVCancelled] = strconv.Itoa(command.Cancelled)
		row[reportCSVP50MS] = formatReportFloat(command.LagP50Ms)
		row[reportCSVP95MS] = formatReportFloat(command.LagP95Ms)
		row[reportCSVP99MS] = formatReportFloat(command.LagP99Ms)
		row[reportCSVValueJSON] = value
		if err := write(row); err != nil {
			return nil, err
		}
	}

	barrierIDs := make([]string, 0, len(rep.Barriers))
	for barrierID := range rep.Barriers {
		barrierIDs = append(barrierIDs, barrierID)
	}
	sort.Strings(barrierIDs)
	for _, barrierID := range barrierIDs {
		barrier := rep.Barriers[barrierID]
		value, err := canonicalReportJSON(barrier)
		if err != nil {
			return nil, fmt.Errorf("序列化 barrier %s 失败: %w", barrierID, err)
		}
		row := newRow("barrier")
		row[reportCSVStageIndex] = strconv.Itoa(barrier.StageIndex)
		row[reportCSVKey] = barrierID
		row[reportCSVPlanned] = strconv.Itoa(barrier.Expected)
		row[reportCSVActual] = strconv.Itoa(barrier.Arrived)
		row[reportCSVSent] = strconv.Itoa(barrier.Released)
		row[reportCSVTimedOut] = strconv.Itoa(barrier.TimedOut)
		row[reportCSVP50MS] = formatReportFloat(barrier.ReleaseLagP50Ms)
		row[reportCSVP95MS] = formatReportFloat(barrier.ReleaseLagP95Ms)
		row[reportCSVP99MS] = formatReportFloat(barrier.ReleaseLagP99Ms)
		row[reportCSVValueJSON] = value
		if err := write(row); err != nil {
			return nil, err
		}
	}

	latencyRows := []struct {
		key           string
		p50, p95, p99 *float64
	}{
		{"connect", rep.Latency.ConnectP50Ms, rep.Latency.ConnectP95Ms, rep.Latency.ConnectP99Ms},
		{"schedule_lag", rep.Latency.ScheduleLagP50Ms, rep.Latency.ScheduleLagP95Ms, rep.Latency.ScheduleLagP99Ms},
		{"barrier_release_lag", rep.Latency.BarrierReleaseLagP50Ms, rep.Latency.BarrierReleaseLagP95Ms, rep.Latency.BarrierReleaseLagP99Ms},
	}
	for _, latency := range latencyRows {
		row := newRow("latency")
		row[reportCSVKey] = latency.key
		row[reportCSVP50MS] = formatReportFloat(latency.p50)
		row[reportCSVP95MS] = formatReportFloat(latency.p95)
		row[reportCSVP99MS] = formatReportFloat(latency.p99)
		if err := write(row); err != nil {
			return nil, err
		}
	}

	legacyKeys := make([]string, 0, len(rep.Legacy))
	for key := range rep.Legacy {
		legacyKeys = append(legacyKeys, key)
	}
	sort.Strings(legacyKeys)
	for _, key := range legacyKeys {
		value, err := canonicalReportJSON(rep.Legacy[key])
		if err != nil {
			return nil, fmt.Errorf("序列化 legacy %s 失败: %w", key, err)
		}
		row := newRow("legacy")
		row[reportCSVKey] = key
		row[reportCSVValueJSON] = value
		if err := write(row); err != nil {
			return nil, err
		}
	}

	disclaimer := newRow("disclaimer")
	disclaimer[reportCSVKey] = "disclaimer"
	disclaimer[reportCSVMessage] = rep.Disclaimer
	if err := write(disclaimer); err != nil {
		return nil, err
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("刷新报告 CSV 失败: %w", err)
	}
	return buffer.Bytes(), nil
}

func writeReportReasonRow(
	write func([]string) error,
	row []string,
	stageIndex *int,
	reason BotLoadVerdictReason,
) error {
	row[reportCSVKey] = string(reason.Key)
	if stageIndex != nil {
		row[reportCSVStageIndex] = strconv.Itoa(*stageIndex)
	}
	row[reportCSVReasonState] = string(reason.State)
	row[reportCSVExpected] = formatReportValue(reason.Expected)
	row[reportCSVActual] = formatReportValue(reason.Actual)
	row[reportCSVUnit] = reason.Unit
	row[reportCSVMessage] = reason.Message
	return write(row)
}

func canonicalReportJSON(value any) (string, error) {
	raw, err := marshalReportJSON(value)
	if err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var normalized any
	if err := decoder.Decode(&normalized); err != nil {
		return "", err
	}
	canonical, err := marshalReportJSON(normalized)
	if err != nil {
		return "", err
	}
	return string(canonical), nil
}

func marshalReportJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

func formatReportTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func formatReportValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		if v == 0 {
			return "0"
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return formatReportValue(float64(v))
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case json.Number:
		return v.String()
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(v)
	}
}

func formatReportFloat(value *float64) string {
	if value == nil {
		return ""
	}
	return formatReportValue(*value)
}
