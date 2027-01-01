package cliupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/httpclient"
)

const (
	latestURL   = "https://api.github.com/repos/wcpe/JianManager/releases/latest"
	downloadURL = "https://github.com/wcpe/JianManager/releases/download/v"
	maxBinary   = 256 << 20
)

type source struct {
	version, dir string
	client       *http.Client
}

func resolve(ctx context.Context, o options, client *http.Client) (source, error) {
	s := source{version: o.version, client: client}
	if o.source != "" {
		dir, err := filepath.Abs(o.source)
		if err != nil || !validVersion(s.version) || strings.Contains(o.source, "://") || strings.HasPrefix(filepath.ToSlash(o.source), "//") {
			return s, errors.New("离线来源需为本地制品目录和正式版本")
		}
		if err := checkPath(dir, false); err != nil {
			return s, err
		}
		s.dir = dir
		return s, nil
	}
	if s.client == nil {
		policy, err := httpclient.NewArtifactPolicy([]string{"api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"})
		if err != nil {
			return s, err
		}
		s.client = policy.Client(&http.Client{}, "cli-update")
		follow := s.client.CheckRedirect
		s.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if via[0].URL.Host != "github.com" || req.URL.Host != "release-assets.githubusercontent.com" && req.URL.Host != "objects.githubusercontent.com" {
				return httpclient.ErrBlockedTarget
			}
			return follow(req, via)
		}
	}
	if s.version == "" {
		raw, err := s.read(ctx, "latest", 2<<20)
		if err != nil {
			return s, err
		}
		var meta struct {
			Tag               string `json:"tag_name"`
			Draft, Prerelease bool
		}
		if json.Unmarshal(raw, &meta) != nil || meta.Draft || meta.Prerelease || !strings.HasPrefix(meta.Tag, "v") {
			return s, errors.New("未取得正式发行标签")
		}
		s.version = strings.TrimPrefix(meta.Tag, "v")
	}
	if !validVersion(s.version) {
		return s, errors.New("发行标签无效")
	}
	return s, nil
}

func (s source) read(ctx context.Context, name string, max int64) ([]byte, error) {
	stream, err := s.open(ctx, name, max)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, max+1))
	if err != nil || int64(len(raw)) > max {
		return nil, fmt.Errorf("无法完整读取发行元数据 %s", name)
	}
	return raw, nil
}

func (s source) open(ctx context.Context, name string, max int64) (io.ReadCloser, error) {
	if s.dir != "" {
		return openRegular(filepath.Join(s.dir, name), max)
	}
	url := downloadURL + s.version + "/" + name
	if name == "latest" {
		url = latestURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取发行文件 %s 失败: %w", name, httpclient.ArtifactError(err))
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > max {
		resp.Body.Close()
		return nil, fmt.Errorf("发行文件 %s 状态或大小无效，HTTP %d", name, resp.StatusCode)
	}
	return resp.Body, nil
}

var checksumLine = regexp.MustCompile("^([0-9a-f]{64}) [ *]([a-zA-Z0-9_.-]+)$")

// checksums.txt 只用于核对固定文件名，不能由其中的名称决定本机输出路径。
func checksum(data []byte, name string) (string, error) {
	var digest string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		match := checksumLine.FindStringSubmatch(line)
		if match == nil {
			return "", errors.New("checksums.txt 格式无效")
		}
		if match[2] == name {
			if digest != "" {
				return "", errors.New("checksums.txt 中的目标制品重复")
			}
			digest = match[1]
		}
	}
	if digest == "" {
		return "", fmt.Errorf("checksums.txt 中缺少 %s", name)
	}
	return digest, nil
}
