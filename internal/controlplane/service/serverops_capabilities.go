package service

// serverOpsCapabilities 是 serverops 业务域「动作 → 所需能力」的唯一真源。
//
// 为什么 JM 要知道具体动作名：这条通道是**透传**的（JM 不解析 payload），
// 如果只看 write 标志位，那「查一眼 TPS」与「踢掉一个玩家」在授权上无从区分，
// 只能一律要 write。把动作名映射到能力后，只读 key 能看、运维 key 能改、
// 高危动作要单独授权，而 JM 仍然不碰 payload 内容。
var serverOpsCapabilities = map[string]string{
	// ---- 只读 ----
	"state":            AgentCapabilityInstanceRead,
	"status":           AgentCapabilityInstanceRead,
	"players":          AgentCapabilityInstanceRead,
	"player.detail":    AgentCapabilityInstanceRead,
	"commands":         AgentCapabilityInstanceRead,
	"help":             AgentCapabilityInstanceRead,
	"bans":             AgentCapabilityInstanceRead,
	"ops":              AgentCapabilityInstanceRead,
	"settings.runtime": AgentCapabilityInstanceRead,
	"config.list":      AgentCapabilityInstanceRead,
	"config.read":      AgentCapabilityInstanceRead,
	// config.catalog 与 config.list 是同一个「列出可编辑配置文件」的只读动作：
	// 探针侧当前发的名字是 catalog，而这张表写的是 list。两者都登记，
	// 因为表漏项的后果不是「少给权限」而是「落进未知动作 ⇒ destructive」——
	// 人类的只读面板会被要求高危档，且默认拒绝。
	"config.catalog": AgentCapabilityInstanceRead,
	// whitelist（读白名单）此前漏登记，同样会掉进最严档；写成只读与 config.read 同档，
	// 真正的改动动作是 whitelist.update，已在下方「运维」段。
	"whitelist":     AgentCapabilityInstanceRead,
	"gamerule.list": AgentCapabilityInstanceRead,
	"gamerules":     AgentCapabilityInstanceRead,
	"plugin.list":   AgentCapabilityInstanceRead,
	"world.list":    AgentCapabilityInstanceRead,
	"chunk.heat":    AgentCapabilityInstanceRead,
	"tick.samples":  AgentCapabilityInstanceRead,
	// API 拆透系列：全是只读诊断，用 instance.read 就够；
	// 它们不像 player.action 那样能改变任何东西。
	"scoreboard.read": AgentCapabilityInstanceRead,
	"scheduler.tasks": AgentCapabilityInstanceRead,
	"plugin.detail":   AgentCapabilityInstanceRead,
	"world.detail":    AgentCapabilityInstanceRead,
	"entity.detail":   AgentCapabilityInstanceRead,
	"plugin.health":   AgentCapabilityInstanceRead,

	// ---- 运维：改配置与运行参数 ----
	"setting.set":        AgentCapabilityInstanceConfigure,
	"config.set":         AgentCapabilityInstanceConfigure,
	"config.unset":       AgentCapabilityInstanceConfigure,
	"gamerule.set":       AgentCapabilityInstanceConfigure,
	"whitelist.update":   AgentCapabilityInstanceConfigure,
	"world.update":       AgentCapabilityInstanceConfigure,
	"world.save":         AgentCapabilityInstanceConfigure,
	"world.spawn":        AgentCapabilityInstanceConfigure,
	"world.border":       AgentCapabilityInstanceConfigure,
	"world.viewdistance": AgentCapabilityInstanceConfigure,
	"server.save":        AgentCapabilityInstanceConfigure,

	// ---- 运维：命令与广播 ----
	"command.execute":  AgentCapabilityInstanceCommand,
	"server.broadcast": AgentCapabilityInstanceCommand,
	"server.title":     AgentCapabilityInstanceCommand,
	"server.actionbar": AgentCapabilityInstanceCommand,

	// ---- 结构性修改 ----
	"world.create":    AgentCapabilityInstanceWrite,
	"plugin.toggle":   AgentCapabilityInstanceWrite,
	"plugin.status":   AgentCapabilityInstanceRead,
	"chunk.forceload": AgentCapabilityInstanceWrite,

	// ---- 高危 ----
	"world.unload":  AgentCapabilityInstanceDestructive,
	"player.action": AgentCapabilityInstanceDestructive,
	"player.admin":  AgentCapabilityInstanceDestructive,
	"player.clear":  AgentCapabilityInstanceDestructive,
}
