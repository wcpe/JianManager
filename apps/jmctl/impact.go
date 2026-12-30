package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wcpe/JianManager/internal/worker/process"
)

type impactCLIArgs struct {
	evidence string
	json     bool
}

func parseImpactCLIArgs(args []string) (impactCLIArgs, error) {
	var out impactCLIArgs
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--evidence":
			if i+1 >= len(args) {
				return out, errors.New("impact: --evidence 需要参数")
			}
			i++
			out.evidence = strings.TrimSpace(args[i])
		case strings.HasPrefix(args[i], "--evidence="):
			out.evidence = strings.TrimSpace(strings.TrimPrefix(args[i], "--evidence="))
		case args[i] == "--json":
			out.json = true
		case args[i] == "--help" || args[i] == "-h":
			return out, errors.New("用法: jmctl impact [--evidence FILE|-] [--json]")
		default:
			return out, fmt.Errorf("impact: 未知参数 %q", args[i])
		}
	}
	return out, nil
}

// runJmctlImpact 只读执行停机预检，不执行停止、重启或卸载。
// evidence 为空时按无法确认负载处理，避免把缺少实时证据误判为空载。
func runJmctlImpact(args []string) error {
	opts, err := parseImpactCLIArgs(args)
	if err != nil {
		return err
	}
	evidence := process.StopPreflightEvidence{}
	if opts.evidence == "" {
		evidence.LoadKnown = false
	} else {
		var r io.Reader
		var closeFile io.Closer
		if opts.evidence == "-" {
			r = os.Stdin
		} else {
			file, openErr := os.Open(opts.evidence)
			if openErr != nil {
				return fmt.Errorf("读取停机证据失败: %w", openErr)
			}
			r, closeFile = file, file
		}
		if closeFile != nil {
			defer closeFile.Close()
		}
		if err := json.NewDecoder(r).Decode(&evidence); err != nil {
			return fmt.Errorf("解析停机证据失败: %w", err)
		}
	}
	result := process.EvaluateStopPreflight(evidence)
	if opts.json {
		return printJSONValue(result)
	}
	if result.Allowed {
		fmt.Println("停机预检通过")
	} else {
		fmt.Println("停机预检拒绝")
	}
	for _, blocker := range result.Blockers {
		fmt.Printf("  · [%s] %s\n", blocker.Code, blocker.Message)
	}
	for _, warning := range result.Warnings {
		fmt.Printf("  · 警告: %s\n", warning)
	}
	if result.RequiresConfirmation {
		fmt.Println("  · 需要用户确认已知中断影响")
	}
	if !result.Allowed {
		return errors.New("停机预检未通过")
	}
	return nil
}
