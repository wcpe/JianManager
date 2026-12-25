package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	ErrInvalidRuntimeType = errors.New("不支持的运行时类型")
	ErrRuntimeNotFound    = errors.New("运行时不存在")
)

type RuntimeLibraryService struct {
	db   *gorm.DB
	pool *cpgrpc.ClientPool
	jdk  *JDKService
}

func NewRuntimeLibraryService(db *gorm.DB, pool *cpgrpc.ClientPool, jdk *JDKService) *RuntimeLibraryService {
	return &RuntimeLibraryService{db: db, pool: pool, jdk: jdk}
}

type RuntimeView struct {
	ID           uint      `json:"id"`
	NodeID       uint      `json:"nodeId"`
	Type         string    `json:"type"`
	Name         string    `json:"name"`
	MajorVersion int       `json:"majorVersion"`
	Version      string    `json:"version"`
	Arch         string    `json:"arch"`
	Path         string    `json:"path"`
	Managed      bool      `json:"managed"`
	CreatedAt    time.Time `json:"createdAt"`
}

type RuntimeCandidate struct {
	Type              string `json:"type"`
	Vendor            string `json:"vendor"`
	Version           string `json:"version"`
	MajorVersion      int    `json:"majorVersion"`
	Arch              string `json:"arch"`
	Path              string `json:"path"`
	AlreadyRegistered bool   `json:"alreadyRegistered"`
}

type RuntimeProbeResult struct {
	Valid     bool              `json:"valid"`
	Error     string            `json:"error,omitempty"`
	Candidate *RuntimeCandidate `json:"candidate,omitempty"`
}

func (s *RuntimeLibraryService) Scan(nodeID uint, types []string) ([]RuntimeCandidate, error) {
	for _, typ := range types {
		typ = strings.ToLower(strings.TrimSpace(typ))
		if typ == "" {
			continue
		}
		if typ != "jdk" {
			return nil, fmt.Errorf("%w: %q（可扫描类型：jdk）", ErrInvalidRuntimeType, typ)
		}
	}
	node, err := s.nodeByID(nodeID)
	if err != nil {
		return nil, err
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return nil, ErrNodeOffline
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	resp, err := client.Worker.ScanRuntimes(ctx, &workerpb.ScanRuntimesRequest{Types: []string{"jdk"}})
	if err != nil {
		return nil, fmt.Errorf("Worker ScanRuntimes RPC 失败: %w", err)
	}
	registered, err := s.registeredPaths(nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]RuntimeCandidate, 0, len(resp.Candidates))
	for _, candidate := range resp.Candidates {
		// 滚动升级时旧节点可能仍返回非 JDK 候选。
		if candidate.GetType() != "jdk" {
			continue
		}
		out = append(out, RuntimeCandidate{
			Type: candidate.Type, Vendor: candidate.Vendor, Version: candidate.Version,
			MajorVersion: int(candidate.MajorVersion), Arch: candidate.Arch, Path: candidate.Path,
			AlreadyRegistered: candidate.AlreadyRegistered || registered[candidate.Type+"\x00"+candidate.Path],
		})
	}
	return out, nil
}

func (s *RuntimeLibraryService) List(nodeID uint) ([]RuntimeView, error) {
	if _, err := s.nodeByID(nodeID); err != nil {
		return nil, err
	}
	jdks, err := s.jdk.List(nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]RuntimeView, 0, len(jdks))
	for _, item := range jdks {
		out = append(out, RuntimeView{ID: item.ID, NodeID: item.NodeID, Type: "jdk", Name: item.Vendor,
			MajorVersion: item.MajorVersion, Version: item.Version, Arch: item.Arch, Path: item.Path,
			Managed: item.Managed, CreatedAt: item.CreatedAt})
	}
	return out, nil
}

func (s *RuntimeLibraryService) Probe(nodeID uint, typ, path string) (*RuntimeProbeResult, error) {
	if strings.ToLower(strings.TrimSpace(typ)) != "jdk" {
		return nil, fmt.Errorf("%w: %q（可探测类型：jdk）", ErrInvalidRuntimeType, typ)
	}
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("path 不能为空")
	}
	node, err := s.nodeByID(nodeID)
	if err != nil {
		return nil, err
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return nil, ErrNodeOffline
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := client.Worker.ProbeRuntime(ctx, &workerpb.ProbeRuntimeRequest{Type: "jdk", Path: path})
	if err != nil {
		return nil, fmt.Errorf("Worker ProbeRuntime RPC 失败: %w", err)
	}
	if !resp.GetValid() || resp.GetCandidate() == nil {
		return &RuntimeProbeResult{Valid: false, Error: resp.GetError()}, nil
	}
	candidate := resp.GetCandidate()
	registered, err := s.registeredPaths(nodeID)
	if err != nil {
		return nil, err
	}
	return &RuntimeProbeResult{Valid: true, Candidate: &RuntimeCandidate{
		Type: candidate.Type, Vendor: candidate.Vendor, Version: candidate.Version,
		MajorVersion: int(candidate.MajorVersion), Arch: candidate.Arch, Path: candidate.Path,
		AlreadyRegistered: registered[candidate.Type+"\x00"+candidate.Path],
	}}, nil
}

type RegisterRuntimeRequest struct {
	Type         string `json:"type" binding:"required"`
	Name         string `json:"name"`
	Vendor       string `json:"vendor"`
	MajorVersion int    `json:"majorVersion"`
	Version      string `json:"version" binding:"required"`
	Arch         string `json:"arch"`
	Path         string `json:"path" binding:"required"`
	Managed      bool   `json:"managed"`
}

func (s *RuntimeLibraryService) Register(nodeID uint, req RegisterRuntimeRequest) (*RuntimeView, error) {
	if strings.ToLower(strings.TrimSpace(req.Type)) != "jdk" {
		return nil, fmt.Errorf("%w: %q（可登记类型：jdk）", ErrInvalidRuntimeType, req.Type)
	}
	vendor := req.Vendor
	if vendor == "" {
		vendor = req.Name
	}
	if vendor == "" || req.MajorVersion == 0 {
		return nil, fmt.Errorf("登记 JDK 需提供 vendor 与 majorVersion")
	}
	item, err := s.jdk.Create(nodeID, CreateJDKRequest{Vendor: vendor, MajorVersion: req.MajorVersion,
		Version: req.Version, Arch: req.Arch, Path: req.Path, Managed: req.Managed})
	if err != nil {
		return nil, err
	}
	return &RuntimeView{ID: item.ID, NodeID: item.NodeID, Type: "jdk", Name: item.Vendor,
		MajorVersion: item.MajorVersion, Version: item.Version, Arch: item.Arch, Path: item.Path,
		Managed: item.Managed, CreatedAt: item.CreatedAt}, nil
}

func (s *RuntimeLibraryService) Delete(nodeID, runtimeID uint, typ string) ([]model.Instance, error) {
	if strings.ToLower(strings.TrimSpace(typ)) != "jdk" {
		return nil, fmt.Errorf("%w: %q", ErrInvalidRuntimeType, typ)
	}
	return s.jdk.Delete(nodeID, runtimeID)
}

func (s *RuntimeLibraryService) registeredPaths(nodeID uint) (map[string]bool, error) {
	paths := make([]string, 0)
	if err := s.db.Model(&model.NodeJDK{}).Where("node_id = ?", nodeID).Pluck("path", &paths).Error; err != nil {
		return nil, fmt.Errorf("查询已登记 JDK 失败: %w", err)
	}
	out := make(map[string]bool, len(paths))
	for _, path := range paths {
		out["jdk\x00"+path] = true
	}
	return out, nil
}

func (s *RuntimeLibraryService) nodeByID(nodeID uint) (*model.Node, error) {
	var node model.Node
	if err := s.db.First(&node, nodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNodeNotFound
		}
		return nil, err
	}
	return &node, nil
}
