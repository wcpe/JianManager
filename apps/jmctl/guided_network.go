package main

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Discovery only describes addresses on this host. It never grants access.
type localAddress struct {
	device string
	prefix netip.Prefix
}

func discoverLocalAddresses() []localAddress {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var list []localAddress
	for _, dev := range interfaces {
		if dev.Flags&net.FlagUp == 0 || dev.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := dev.Addrs()
		if err != nil {
			continue
		}
		name := strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return '?'
			}
			return r
		}, dev.Name)
		for _, raw := range addrs {
			n, e := netip.ParsePrefix(raw.String())
			if e != nil || !n.Addr().Is4() || !n.Addr().IsGlobalUnicast() {
				continue
			}
			list = append(list, localAddress{name, n})
		}
	}
	slices.SortFunc(list, func(a, b localAddress) int {
		if x := strings.Compare(a.device, b.device); x != 0 {
			return x
		}
		return a.prefix.Addr().Compare(b.prefix.Addr())
	})
	return list
}

func privatePrefix(p netip.Prefix) bool {
	if !p.IsValid() || !p.Addr().Is4() || !p.Addr().IsPrivate() || p != p.Masked() {
		return false
	}
	switch p.Addr().As4()[0] {
	case 10:
		return p.Bits() >= 8
	case 172:
		return p.Bits() >= 12
	case 192:
		return p.Bits() >= 16
	}
	return false
}

func (ui *jmctlTUI) chooseAddress(list []localAddress, primary string) string {
	alias := primary != ""
	fallback := "127.0.0.1"
	title := "面板入口 · 仅列出已启用的私网 IPv4。通过 WireGuard 访问时请选择隧道接口。"
	if alias {
		fallback = ""
		title = "额外入口 · 可跳过。仅在需要第二个本机地址时选择，沿用相同来源限制。"
	}
	fmt.Fprintln(ui.out, title)
	var options []string
	for _, item := range list {
		ip := item.prefix.Addr()
		if ip.String() == primary || !alias && !ip.IsPrivate() {
			continue
		}
		options = append(options, ip.String())
		note := ""
		if !ip.IsPrivate() {
			note = "  非私网目的地址，确认隧道路由后再选"
		}
		fmt.Fprintf(ui.out, "  %d. %s  %s%s\n", len(options), item.device, item.prefix, note)
	}
	prompt := "输入编号或 IPv4，回车仅本机，0 取消"
	if alias {
		prompt = "输入编号或 IPv4，回车跳过，0 取消"
	}
	for ui.err == nil {
		input := ui.read(prompt, "")
		if input == "" {
			return fallback
		}
		if input == "0" {
			return "0"
		}
		if i, err := strconv.Atoi(input); err == nil && i > 0 && i <= len(options) {
			return options[i-1]
		}
		if a, err := netip.ParseAddr(input); err == nil && a.Is4() && input != primary && (alias && a.IsGlobalUnicast() || !alias && (a.IsPrivate() || input == fallback)) {
			if input == fallback || slices.Contains(options, input) {
				return input
			}
			if _, err := localDevice(a); err == nil {
				return input
			}
		}
		fmt.Fprintln(ui.out, "请选列表中的编号，或输入已启用的本机地址。")
	}
	return "0"
}

func suggestedSources(list []localAddress, bind string) []localAddress {
	var out []localAddress
	seen := map[netip.Prefix]bool{}
	for _, selected := range []bool{true, false} {
		for _, v := range list {
			if (v.prefix.Addr().String() == bind) != selected {
				continue
			}
			p := v.prefix.Masked()
			if !privatePrefix(p) || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, localAddress{v.device, p})
		}
	}
	return out
}

func selectedSources(input string, options []localAddress, bind string) (string, bool) {
	var entries []string
	for _, part := range strings.Split(strings.ReplaceAll(input, "，", ","), ",") {
		part = strings.TrimSpace(part)
		if n, err := strconv.Atoi(part); err == nil && n > 0 && n <= len(options) {
			part = options[n-1].prefix.String()
		}
		if a, err := netip.ParseAddr(part); err == nil && a.Is4() {
			part += "/32"
		}
		p, e := netip.ParsePrefix(part)
		if e != nil || !privatePrefix(p) {
			return "", false
		}
		if !slices.Contains(entries, p.String()) {
			entries = append(entries, p.String())
		}
	}
	result := strings.Join(entries, ",")
	if _, e := validatedSources(bind, result); e != nil {
		return "", false
	}
	return result, true
}

func (ui *jmctlTUI) chooseSources(list []localAddress, bind string) string {
	options := suggestedSources(list, bind)
	fmt.Fprintln(ui.out, "允许哪些设备访问？按网卡掩码推算的网段仅供选择。首次注册请限可信设备。")
	for i, v := range options {
		suffix := ""
		if v.prefix.Bits() == 32 {
			suffix = "  单地址，不包含其他设备"
		}
		fmt.Fprintf(ui.out, "  %d. %s  %s%s\n", i+1, v.device, v.prefix, suffix)
	}
	for ui.err == nil {
		s := ui.read("选择编号，也可输入设备 IPv4 或私网 CIDR。多个用逗号分隔，0 取消", "")
		if s == "0" {
			break
		}
		if result, ok := selectedSources(s, options, bind); ok {
			return result
		}
		fmt.Fprintln(ui.out, "请明确选择来源。只接受私网 IPv4 或对齐的网段，含本机最多 32 段。")
	}
	return ""
}
