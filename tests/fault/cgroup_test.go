//go:build linux

package fault

import (
	"testing"

	"github.com/pengtang1024/kore-plugin-discover/internal/probe"
)

// TestCgroupLimitFault 注入 cgroup 超限，期望三个方法按 cgroupContract 返回
// E_UNSUPPORTED「cgroup 限额触发」。
//
// 无物理面注明（task-183 · matrix-retirement-audit §3.7 ②）：本仓无限额面（探测
// 执行面不创建控制组、无 memory.max/pids.max 约束点），cgroup 限制在 discover 没有
// 可注入的生产面——本 cell 保留为 classify() 的映射护栏：E_UNSUPPORTED 的语义是
// 「插件不自建 cgroup 限额」，不是物理 OOM 的协议码；锁「若未来加限额面，协议码
// 与文案不漂」，删除等于撤护栏，不补伪真实用例。
func TestCgroupLimitFault(t *testing.T) {
	assertFault(t, probe.FaultCgroup, cgroupContract)
}
