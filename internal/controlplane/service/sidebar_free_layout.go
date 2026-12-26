package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const (
	// FreeLayoutVersion 侧边栏自由布局协议版本（当前仅有 v1）。
	FreeLayoutVersion = 1

	// FreeLayoutNodeTypeInstance / FreeLayoutNodeTypeFolder 布局节点类型。
	FreeLayoutNodeTypeInstance = "instance"
	FreeLayoutNodeTypeFolder   = "folder"

	sidebarFreeLayoutMaxRootNodes     = 2000
	sidebarFreeLayoutMaxFolders       = 500
	sidebarFreeLayoutMaxInstanceRefs  = 5000
	sidebarFreeLayoutMaxFolderIDLen   = 64
	sidebarFreeLayoutMaxFolderNameLen = 128
)

// ErrSidebarFreeLayoutInvalid 布局校验失败哨兵错误（路由层映射为 400 INVALID_REQUEST）。
var ErrSidebarFreeLayoutInvalid = errors.New("侧边栏自由布局不合法")

// FreeLayout 侧边栏自由布局的完整文档。
type FreeLayout struct {
	Version int              `json:"version"`
	Root    []FreeLayoutNode `json:"root"`
}

// FreeLayoutNode 布局根节点：instance 或 folder（文件夹为扁平结构，不做嵌套）。
type FreeLayoutNode struct {
	Type         string `json:"type"`
	InstanceID   uint   `json:"instanceId,omitempty"`
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty"`
	Items        []uint `json:"items,omitempty"`
	Pinned       []uint `json:"pinned,omitempty"`
	FolderPinned bool   `json:"folderPinned,omitempty"`
}

// MarshalJSON 按节点类型输出规范化的 JSON 形状：
// instance 只含 type/instanceId（不含 folderPinned）；folder 的 items/pinned 始终输出为数组（nil → []），
// folderPinned 仅在 true 时输出。
func (n FreeLayoutNode) MarshalJSON() ([]byte, error) {
	if n.Type == FreeLayoutNodeTypeInstance {
		return json.Marshal(struct {
			Type       string `json:"type"`
			InstanceID uint   `json:"instanceId"`
		}{
			Type:       n.Type,
			InstanceID: n.InstanceID,
		})
	}
	items := n.Items
	if items == nil {
		items = []uint{}
	}
	pinned := n.Pinned
	if pinned == nil {
		pinned = []uint{}
	}
	return json.Marshal(struct {
		Type         string `json:"type"`
		ID           string `json:"id"`
		Name         string `json:"name"`
		Items        []uint `json:"items"`
		Pinned       []uint `json:"pinned"`
		FolderPinned bool   `json:"folderPinned,omitempty"`
	}{
		Type:         n.Type,
		ID:           n.ID,
		Name:         n.Name,
		Items:        items,
		Pinned:       pinned,
		FolderPinned: n.FolderPinned,
	})
}

func invalidFreeLayout(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrSidebarFreeLayoutInvalid, fmt.Sprintf(format, args...))
}

// ValidateFreeLayout 校验并就地规范化侧边栏自由布局。
//
// 校验规则：version==1；root 上限 2000、folder 上限 500、实例引用总数上限 5000；
// folder id 去空白后 1..64 字符且全局唯一、不允许控制字符；folder name 去空白后
// 1..128 字符；items/pinned 内部不得重复且 pinned 必须为 items 子集；实例 ID 必须 >0；
// 同一实例在整个布局中最多出现一次；type 只能是 instance/folder。
// 规范化：trim folder id/name，nil 切片（root/items/pinned）替换为空数组。
func ValidateFreeLayout(layout *FreeLayout) error {
	if layout == nil {
		return invalidFreeLayout("布局不能为空")
	}
	if layout.Version != FreeLayoutVersion {
		return invalidFreeLayout("version 必须为 %d", FreeLayoutVersion)
	}
	if len(layout.Root) > sidebarFreeLayoutMaxRootNodes {
		return invalidFreeLayout("root 最多 %d 项", sidebarFreeLayoutMaxRootNodes)
	}
	if layout.Root == nil {
		layout.Root = []FreeLayoutNode{}
	}

	seenInstances := make(map[uint]struct{})
	seenFolderIDs := make(map[string]struct{})
	folderCount := 0
	instanceRefs := 0

	for i := range layout.Root {
		node := &layout.Root[i]
		switch node.Type {
		case FreeLayoutNodeTypeInstance:
			if node.InstanceID == 0 {
				return invalidFreeLayout("第 %d 项 instanceId 必须大于 0", i+1)
			}
			instanceRefs++
			if instanceRefs > sidebarFreeLayoutMaxInstanceRefs {
				return invalidFreeLayout("实例引用总数最多 %d 个", sidebarFreeLayoutMaxInstanceRefs)
			}
			if _, dup := seenInstances[node.InstanceID]; dup {
				return invalidFreeLayout("实例 %d 在布局中重复出现", node.InstanceID)
			}
			seenInstances[node.InstanceID] = struct{}{}
			// 规范化：instance 节点不携带文件夹字段（含 folderPinned）。
			node.ID = ""
			node.Name = ""
			node.Items = nil
			node.Pinned = nil
			node.FolderPinned = false

		case FreeLayoutNodeTypeFolder:
			folderCount++
			if folderCount > sidebarFreeLayoutMaxFolders {
				return invalidFreeLayout("文件夹数量最多 %d 个", sidebarFreeLayoutMaxFolders)
			}

			id := strings.TrimSpace(node.ID)
			if id == "" {
				return invalidFreeLayout("第 %d 项文件夹 id 不能为空", i+1)
			}
			if utf8.RuneCountInString(id) > sidebarFreeLayoutMaxFolderIDLen {
				return invalidFreeLayout("第 %d 项文件夹 id 最多 %d 个字符", i+1, sidebarFreeLayoutMaxFolderIDLen)
			}
			if strings.IndexFunc(id, unicode.IsControl) >= 0 {
				return invalidFreeLayout("第 %d 项文件夹 id 不允许包含控制字符", i+1)
			}
			if _, dup := seenFolderIDs[id]; dup {
				return invalidFreeLayout("文件夹 id %q 重复", id)
			}
			seenFolderIDs[id] = struct{}{}
			node.ID = id

			name := strings.TrimSpace(node.Name)
			if name == "" {
				return invalidFreeLayout("第 %d 项文件夹名称不能为空", i+1)
			}
			if utf8.RuneCountInString(name) > sidebarFreeLayoutMaxFolderNameLen {
				return invalidFreeLayout("第 %d 项文件夹名称最多 %d 个字符", i+1, sidebarFreeLayoutMaxFolderNameLen)
			}
			node.Name = name

			if node.Items == nil {
				node.Items = []uint{}
			}
			if node.Pinned == nil {
				node.Pinned = []uint{}
			}
			itemSet := make(map[uint]struct{}, len(node.Items))
			for _, instanceID := range node.Items {
				if instanceID == 0 {
					return invalidFreeLayout("文件夹 %q 的 items 中实例 ID 必须大于 0", id)
				}
				if _, dup := itemSet[instanceID]; dup {
					return invalidFreeLayout("文件夹 %q 的 items 中实例 %d 重复", id, instanceID)
				}
				itemSet[instanceID] = struct{}{}
				instanceRefs++
				if instanceRefs > sidebarFreeLayoutMaxInstanceRefs {
					return invalidFreeLayout("实例引用总数最多 %d 个", sidebarFreeLayoutMaxInstanceRefs)
				}
				if _, dup := seenInstances[instanceID]; dup {
					return invalidFreeLayout("实例 %d 在布局中重复出现", instanceID)
				}
				seenInstances[instanceID] = struct{}{}
			}

			pinnedSet := make(map[uint]struct{}, len(node.Pinned))
			for _, instanceID := range node.Pinned {
				if _, dup := pinnedSet[instanceID]; dup {
					return invalidFreeLayout("文件夹 %q 的 pinned 中实例 %d 重复", id, instanceID)
				}
				pinnedSet[instanceID] = struct{}{}
				if _, ok := itemSet[instanceID]; !ok {
					return invalidFreeLayout("文件夹 %q 的 pinned 实例 %d 不在 items 中", id, instanceID)
				}
			}

			// 规范化：folder 节点不携带 instanceId。
			node.InstanceID = 0

		default:
			return invalidFreeLayout("第 %d 项 type 必须为 instance 或 folder", i+1)
		}
	}
	return nil
}

// emptyFreeLayout 返回默认空布局（root 为 [] 而非 nil）。
func emptyFreeLayout() *FreeLayout {
	return &FreeLayout{Version: FreeLayoutVersion, Root: []FreeLayoutNode{}}
}

// normalizeFreeLayoutOutput 保证读取后的布局切片字段不为 nil。
func normalizeFreeLayoutOutput(layout *FreeLayout) {
	if layout.Root == nil {
		layout.Root = []FreeLayoutNode{}
	}
	for i := range layout.Root {
		node := &layout.Root[i]
		if node.Type != FreeLayoutNodeTypeFolder {
			continue
		}
		if node.Items == nil {
			node.Items = []uint{}
		}
		if node.Pinned == nil {
			node.Pinned = []uint{}
		}
	}
}

// SidebarFreeLayoutService 侧边栏自由布局持久化服务。
type SidebarFreeLayoutService struct {
	db *gorm.DB
}

// NewSidebarFreeLayoutService 创建侧边栏自由布局服务。
func NewSidebarFreeLayoutService(db *gorm.DB) *SidebarFreeLayoutService {
	return &SidebarFreeLayoutService{db: db}
}

// GetFreeLayout 读取指定用户的布局；无记录时返回 version=1、root=[] 的默认空布局。
func (s *SidebarFreeLayoutService) GetFreeLayout(userID uint) (*FreeLayout, error) {
	var row model.SidebarFreeLayout
	err := s.db.Where("user_id = ?", userID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return emptyFreeLayout(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取侧边栏自由布局失败: %w", err)
	}
	var layout FreeLayout
	if err := json.Unmarshal([]byte(row.Payload), &layout); err != nil {
		return nil, fmt.Errorf("解析侧边栏自由布局失败: %w", err)
	}
	normalizeFreeLayoutOutput(&layout)
	return &layout, nil
}

// SaveFreeLayout 校验、规范化并按 user_id upsert 保存布局。
func (s *SidebarFreeLayoutService) SaveFreeLayout(userID uint, layout *FreeLayout) (*FreeLayout, error) {
	if err := ValidateFreeLayout(layout); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(layout)
	if err != nil {
		return nil, fmt.Errorf("序列化侧边栏自由布局失败: %w", err)
	}
	now := time.Now()
	row := model.SidebarFreeLayout{
		UserID:    userID,
		Payload:   string(payload),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"payload":    string(payload),
			"updated_at": now,
		}),
	}).Create(&row).Error; err != nil {
		return nil, fmt.Errorf("保存侧边栏自由布局失败: %w", err)
	}

	result := &FreeLayout{
		Version: layout.Version,
		Root:    make([]FreeLayoutNode, len(layout.Root)),
	}
	copy(result.Root, layout.Root)
	return result, nil
}
